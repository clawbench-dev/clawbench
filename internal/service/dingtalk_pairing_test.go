package service_test

import (
	"database/sql"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/service"
	"clawbench/internal/store"
)

// setupTestDBForPairing builds the pairing table exactly as production does
// (internal/service/database.go), so the tests exercise the real constraints.
func setupTestDBForPairing(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS dingtalk_pairings (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			pair_key        TEXT NOT NULL UNIQUE,
			kind            TEXT NOT NULL,
			staff_id        TEXT NOT NULL DEFAULT '',
			conversation_id TEXT NOT NULL DEFAULT '',
			requester_name  TEXT NOT NULL DEFAULT '',
			group_name      TEXT NOT NULL DEFAULT '',
			status          TEXT NOT NULL DEFAULT 'pending',
			created_at      DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_dingtalk_pairing_key ON dingtalk_pairings(pair_key);
	`)
	require.NoError(t, err)

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)
	return db
}

func TestDingTalkPairingLifecycle(t *testing.T) {
	setupTestDBForPairing(t)

	// First contact: nobody has asked yet.
	_, found, err := service.GetDingTalkPairing(service.PairingKeyForPerson("staff-1"))
	require.NoError(t, err)
	assert.False(t, found, "a stranger has no row before asking")

	require.NoError(t, service.UpsertDingTalkPairing(
		service.PairingKeyForPerson("staff-1"), service.PairingKindPerson, "staff-1", "", "小明", ""))

	row, found, err := service.GetDingTalkPairing(service.PairingKeyForPerson("staff-1"))
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, service.PairingStatusPending, row.Status)
	assert.Equal(t, "小明", row.RequesterName)
	require.False(t, row.UpdatedAt.IsZero(), "the row must carry its last-change time")
	// The gate's re-ask window compares this against time.Now(), so a stamp in
	// the wrong zone reads as "ancient" and re-notifies the owner every message.
	assert.WithinDuration(t, time.Now().UTC(), row.UpdatedAt, 2*time.Minute)

	require.NoError(t, service.ApproveDingTalkPairing(service.PairingKeyForPerson("staff-1")))
	row, _, err = service.GetDingTalkPairing(service.PairingKeyForPerson("staff-1"))
	require.NoError(t, err)
	assert.Equal(t, service.PairingStatusApproved, row.Status)
}

// A row's key is its scope. Group approval must not leak into a member's own
// direct chat, which is why the two kinds are separate keys.
func TestDingTalkPairingKeysAreScopedPerKind(t *testing.T) {
	setupTestDBForPairing(t)

	require.NoError(t, service.UpsertDingTalkPairing(
		service.PairingKeyForGroup("cid-group"), service.PairingKindGroup, "", "cid-group", "", "研发群"))
	require.NoError(t, service.ApproveDingTalkPairing(service.PairingKeyForGroup("cid-group")))

	_, found, err := service.GetDingTalkPairing(service.PairingKeyForPerson("staff-in-group"))
	require.NoError(t, err)
	assert.False(t, found, "admitting a group must not admit a person's DM")

	row, found, err := service.GetDingTalkPairing(service.PairingKeyForGroup("cid-group"))
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "研发群", row.GroupName)
}

// A chatty applicant re-asks on every message. The row must stay one row, and a
// refresh must not overwrite known names with blanks or demote a decision.
func TestDingTalkPairingUpsertIsIdempotentAndRespectsDecisions(t *testing.T) {
	setupTestDBForPairing(t)
	key := service.PairingKeyForPerson("staff-2")

	require.NoError(t, service.UpsertDingTalkPairing(key, service.PairingKindPerson, "staff-2", "", "阿芳", ""))
	require.NoError(t, service.UpsertDingTalkPairing(key, service.PairingKindPerson, "staff-2", "", "", ""))
	row, _, err := service.GetDingTalkPairing(key)
	require.NoError(t, err)
	assert.Equal(t, "阿芳", row.RequesterName, "an empty name must not erase a known one")

	list, err := service.ListDingTalkPairings(service.PairingStatusPending)
	require.NoError(t, err)
	assert.Len(t, list, 1, "one scope is one row")

	require.NoError(t, service.ApproveDingTalkPairing(key))
	require.NoError(t, service.UpsertDingTalkPairing(key, service.PairingKindPerson, "staff-2", "", "阿芳", ""))
	row, _, err = service.GetDingTalkPairing(key)
	require.NoError(t, err)
	assert.Equal(t, service.PairingStatusApproved, row.Status, "asking again must not demote a decision")

	// A rejected applicant who comes back is asking the owner again, so the
	// request becomes visible once more instead of staying closed forever.
	require.NoError(t, service.RejectDingTalkPairing(key))
	require.NoError(t, service.UpsertDingTalkPairing(key, service.PairingKindPerson, "staff-2", "", "阿芳", ""))
	row, _, err = service.GetDingTalkPairing(key)
	require.NoError(t, err)
	assert.Equal(t, service.PairingStatusPending, row.Status)
}

// An unknown status is a bug at the call site, not a value to store: parking a
// row in a state the gate reads as neither allowed nor asked would mute the
// applicant with no record of why.
func TestSetDingTalkPairingStatusRejectsUnknown(t *testing.T) {
	setupTestDBForPairing(t)
	key := service.PairingKeyForPerson("staff-3")
	require.NoError(t, service.UpsertDingTalkPairing(key, service.PairingKindPerson, "staff-3", "", "n", ""))

	err := service.SetDingTalkPairingStatus(key, "maybe")
	require.Error(t, err)

	row, _, err := service.GetDingTalkPairing(key)
	require.NoError(t, err)
	assert.Equal(t, service.PairingStatusPending, row.Status, "a rejected write changes nothing")
}

// The queue is finite (Qoder's limit, im/channel.mjs:73129): past it a new
// request fails loudly rather than joining a pile nobody will read.
func TestUpsertDingTalkPairingCapsPendingQueue(t *testing.T) {
	setupTestDBForPairing(t)

	inside := service.PairingKeyForPerson("already-filed")
	require.NoError(t, service.UpsertDingTalkPairing(inside, service.PairingKindPerson, "already-filed", "", "n", ""))
	for i := 0; i < 99; i++ {
		key := service.PairingKeyForPerson("filed-" + strconv.Itoa(i))
		require.NoError(t, service.UpsertDingTalkPairing(key, service.PairingKindPerson, key, "", "n", ""))
	}

	// The queue is at the cap: a NEW applicant is refused rather than joining a
	// pile nobody will read.
	err := service.UpsertDingTalkPairing(service.PairingKeyForPerson("staff-late"),
		service.PairingKindPerson, "staff-late", "", "n", "")
	require.ErrorIs(t, err, service.ErrPairingQueueFull)

	// An applicant already inside it still refreshes their own row, so a full
	// queue cannot freeze the names already on it.
	require.NoError(t, service.UpsertDingTalkPairing(inside, service.PairingKindPerson,
		"already-filed", "", "改名后", ""))
	row, _, err := service.GetDingTalkPairing(inside)
	require.NoError(t, err)
	assert.Equal(t, "改名后", row.RequesterName)
}

// A rejected applicant who asks again re-opens their row, but that re-open must
// still count against the pending cap — a decision cannot grow the queue.
func TestUpsertDingTalkPairingReopensRejectedWithinCap(t *testing.T) {
	setupTestDBForPairing(t)
	key := service.PairingKeyForPerson("returning")
	require.NoError(t, service.UpsertDingTalkPairing(
		key, service.PairingKindPerson, "returning", "", "n", ""))
	require.NoError(t, service.RejectDingTalkPairing(key))
	require.NoError(t, service.UpsertDingTalkPairing(
		key, service.PairingKindPerson, "returning", "", "n", ""))

	row, _, err := service.GetDingTalkPairing(key)
	require.NoError(t, err)
	assert.Equal(t, service.PairingStatusPending, row.Status, "asking again re-opens a rejected row")

	// The re-opened row occupies one slot of the 100-entry queue.
	for i := 0; i < 99; i++ {
		k := service.PairingKeyForPerson("filler-" + strconv.Itoa(i))
		require.NoError(t, service.UpsertDingTalkPairing(
			k, service.PairingKindPerson, k, "", "n", ""))
	}
	err = service.UpsertDingTalkPairing(
		service.PairingKeyForPerson("late"), service.PairingKindPerson, "late", "", "n", "")
	require.ErrorIs(t, err, service.ErrPairingQueueFull)
}

func TestListDingTalkPairingsOnlyKnowsRealStatuses(t *testing.T) {
	setupTestDBForPairing(t)
	require.NoError(t, service.UpsertDingTalkPairing(service.PairingKeyForPerson("staff-4"),
		service.PairingKindPerson, "staff-4", "", "n", ""))

	all, err := service.ListDingTalkPairings("")
	require.NoError(t, err)
	assert.Len(t, all, 1)

	// A typo must not read as "everything".
	none, err := service.ListDingTalkPairings("whatever")
	require.NoError(t, err)
	assert.Empty(t, none)
}
