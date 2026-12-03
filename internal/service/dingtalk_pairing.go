package service

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"clawbench/internal/store"
)

// Access pairing (准入配对) is the DingTalk channel's first-contact gate, the
// equivalent of Qoder's 机器人主人 approving an unknown applicant. It only
// exists while `dingtalk.users` is non-empty: that list doubles as the owner
// set, so a deployment with no owners configured has nobody to ask and keeps
// the old auto-subscribe behaviour.
//
// One row per applicant scope, keyed by pair_key ("person:<staffId>" or
// "group:<openConversationId>"). A group row covers the whole conversation —
// every member talks into the same shared session, so admitting the group is
// one decision, not one per member.

// Pairing kinds and statuses. Strings, not ints, because they are what the
// table and the card callback carry.
const (
	PairingKindPerson     = "person"
	PairingKindGroup      = "group"
	PairingStatusPending  = "pending"
	PairingStatusApproved = "approved"
	PairingStatusRejected = "rejected"

	// pairingListLimit bounds a status listing. It matches the queue cap so a
	// listing is never a silent subset of what the owner still has to decide.
	pairingListLimit = 100
)

// PairingKeyForPerson is the pair_key of one DingTalk staff id.
func PairingKeyForPerson(staffID string) string { return "person:" + staffID }

// PairingKeyForGroup is the pair_key of one group conversation.
func PairingKeyForGroup(conversationID string) string { return "group:" + conversationID }

// DingTalkPairing is one pairing row.
type DingTalkPairing struct {
	PairKey        string
	Kind           string
	StaffID        string
	ConversationID string
	RequesterName  string
	GroupName      string
	Status         string
	// UpdatedAt is when the row last changed (request filed, names refreshed, or
	// decided). SQLite stores CURRENT_TIMESTAMP in UTC without an indicator, so
	// this is UTC by construction.
	UpdatedAt time.Time
}

// pairingPendingCap bounds the open queue, Qoder's limit (im/channel.mjs:73129).
// Filing past the cap fails loudly instead of burying requests nobody will read.
const pairingPendingCap = 100

// ErrPairingQueueFull means the owner has enough unanswered requests already.
var ErrPairingQueueFull = errors.New("dingtalk: pairing queue is full")

// UpsertDingTalkPairing records an access request. Idempotent by pair_key:
//
//   - no row            -> a new pending request;
//   - pending           -> the names are refreshed, nothing else changes (this
//     is what keeps a chatty applicant from raising one card per message);
//   - approved          -> the decision WINS: the row stays approved and is not
//     silently demoted, because the sender already has access and re-asking is
//     a no-op rather than a new request;
//   - rejected          -> re-opened as pending: an applicant who asks again is
//     asking the owner again, so the request has to become visible once more.
//
// An empty name never overwrites a known one (same rule as the group tables).
func UpsertDingTalkPairing(pairKey, kind, staffID, conversationID, requesterName, groupName string) error {
	if pairKey == "" || kind == "" || !store.DBReady() {
		return nil
	}
	// Qoder counts pending across every bot before filing a new one. Same rule
	// here, but only for a row that does not exist yet: an applicant already in
	// the queue keeps being able to refresh their own entry, or a full queue
	// would freeze every name in it against the day it was filed.
	if _, found, err := GetDingTalkPairing(pairKey); err == nil && !found {
		if n, err := countDingTalkPairings(PairingStatusPending); err == nil && n >= pairingPendingCap {
			return ErrPairingQueueFull
		}
	}
	_, err := store.WriteExec(
		`INSERT INTO dingtalk_pairings
			(pair_key, kind, staff_id, conversation_id, requester_name, group_name, status, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, 'pending', CURRENT_TIMESTAMP)
		 ON CONFLICT(pair_key) DO UPDATE SET
			requester_name = CASE WHEN excluded.requester_name = '' THEN dingtalk_pairings.requester_name
				ELSE excluded.requester_name END,
			group_name = CASE WHEN excluded.group_name = '' THEN dingtalk_pairings.group_name
				ELSE excluded.group_name END,
			status = CASE WHEN dingtalk_pairings.status IN ('approved', 'pending')
				THEN dingtalk_pairings.status ELSE 'pending' END,
			updated_at = CURRENT_TIMESTAMP`,
		pairKey, kind, staffID, conversationID, requesterName, groupName,
	)
	if err != nil {
		slog.Warn("dingtalk_pairing: upsert failed", "error", err, "pair_key", pairKey)
	}
	return err
}

// RefreshDingTalkPairingNames updates the display names of a pending request
// without touching updated_at. The gate's re-ask window is measured from the
// last card, so a name refresh must not extend it.
func RefreshDingTalkPairingNames(pairKey, requesterName, groupName string) error {
	if pairKey == "" || !store.DBReady() {
		return nil
	}
	_, err := store.WriteExec(
		`UPDATE dingtalk_pairings SET
			requester_name = CASE WHEN ? = '' THEN requester_name ELSE ? END,
			group_name = CASE WHEN ? = '' THEN group_name ELSE ? END
		 WHERE pair_key = ? AND status = 'pending'`,
		requesterName, requesterName, groupName, groupName, pairKey,
	)
	if err != nil {
		slog.Warn("dingtalk_pairing: name refresh failed", "error", err, "pair_key", pairKey)
	}
	return err
}

// ApproveDingTalkPairing marks one request as allowed. Unknown key is not an
// error: the owner may click a card whose row a cleanup dropped, and the card
// still has to reach its terminal state.
func ApproveDingTalkPairing(pairKey string) error {
	return setDingTalkPairingStatus(pairKey, PairingStatusApproved)
}

// RejectDingTalkPairing marks one request as ignored.
func RejectDingTalkPairing(pairKey string) error {
	return setDingTalkPairingStatus(pairKey, PairingStatusRejected)
}

// SetDingTalkPairingStatus records an owner's decision. Only the two known
// statuses are accepted: a typo must not park a row in a state the gate reads
// as neither allowed nor asked.
func SetDingTalkPairingStatus(pairKey, status string) error {
	if status != PairingStatusApproved && status != PairingStatusRejected {
		return fmt.Errorf("dingtalk_pairing: unknown pairing status %q", status)
	}
	return setDingTalkPairingStatus(pairKey, status)
}

func setDingTalkPairingStatus(pairKey, status string) error {
	if pairKey == "" || !store.DBReady() {
		return nil
	}
	_, err := store.WriteExec(
		`UPDATE dingtalk_pairings SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE pair_key = ?`,
		status, pairKey,
	)
	if err != nil {
		slog.Warn("dingtalk_pairing: status update failed", "error", err, "pair_key", pairKey, "status", status)
	}
	return err
}

// GetDingTalkPairing reads one row. found=false means the applicant never asked
// (the common case for a first message); a read failure is returned as an error
// so the caller decides how strict to be.
func GetDingTalkPairing(pairKey string) (DingTalkPairing, bool, error) {
	if pairKey == "" || !store.ReadDBReady() {
		return DingTalkPairing{}, false, nil
	}
	var (
		p         DingTalkPairing
		updatedAt sql.NullString
		err       error
	)
	err = store.ReadDB().QueryRow(
		`SELECT pair_key, kind, staff_id, conversation_id, requester_name, group_name, status, updated_at
		 FROM dingtalk_pairings WHERE pair_key = ?`, pairKey,
	).Scan(&p.PairKey, &p.Kind, &p.StaffID, &p.ConversationID,
		&p.RequesterName, &p.GroupName, &p.Status, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return DingTalkPairing{}, false, nil
	}
	if err != nil {
		return DingTalkPairing{}, false, err
	}
	p.UpdatedAt = parsePairingTime(updatedAt.String)
	return p, true, nil
}

// parsePairingTime reads one SQLite CURRENT_TIMESTAMP value. An unparseable
// stamp becomes the zero time, which the gate treats as "long ago" — the safe
// direction, because it re-asks rather than going quiet forever.
func parsePairingTime(s string) time.Time {
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// countDingTalkPairings returns how many rows carry one status.
func countDingTalkPairings(status string) (int, error) {
	if !store.ReadDBReady() {
		return 0, nil
	}
	var n int
	err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM dingtalk_pairings WHERE status = ?`, status).Scan(&n)
	return n, err
}

// ListDingTalkPairings returns the rows with one status ("" = every status),
// newest request first. An unrecognized status yields NO rows rather than all
// of them, so a typo cannot turn a pending list into an everything list. Used
// for diagnosis and by the owner-facing listings; the inbound gate always does
// a keyed lookup instead.
func ListDingTalkPairings(status string) ([]DingTalkPairing, error) {
	if !store.ReadDBReady() {
		return nil, nil
	}
	query := `SELECT pair_key, kind, staff_id, conversation_id, requester_name, group_name, status, updated_at
	          FROM dingtalk_pairings`
	var args []any
	switch status {
	case "":
	case PairingStatusPending, PairingStatusApproved, PairingStatusRejected:
		query += ` WHERE status = ?`
		args = append(args, status)
	default:
		return nil, nil
	}
	query += ` ORDER BY updated_at DESC, id DESC LIMIT ` + strconv.Itoa(pairingListLimit)
	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []DingTalkPairing
	for rows.Next() {
		var (
			p         DingTalkPairing
			updatedAt sql.NullString
		)
		if err := rows.Scan(&p.PairKey, &p.Kind, &p.StaffID, &p.ConversationID,
			&p.RequesterName, &p.GroupName, &p.Status, &updatedAt); err != nil {
			return nil, err
		}
		p.UpdatedAt = parsePairingTime(updatedAt.String)
		out = append(out, p)
	}
	return out, rows.Err()
}
