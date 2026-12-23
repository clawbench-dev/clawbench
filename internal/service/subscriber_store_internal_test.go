package service

import (
	"testing"

	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
	_ "modernc.org/sqlite"
)

// The shared store must keep the two semantic differences between channels:
// Feishu/DingTalk preserve a manual config subscriber's source on upsert, while
// WeChat (which has no manual source) lets a stream upsert overwrite it.
func TestSubscriberStore_ManualSourcePreservedOnlyOnConfigChannels(t *testing.T) {
	for _, tc := range []struct {
		name string
		st   subscriberStore
		keep bool
	}{
		{"feishu", feishuSubscriberStore, true},
		{"dingtalk", dingTalkSubscriberStore, true},
		{"wechat", weChatSubscriberStore, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := testfixtures.InMemoryDB()
			if err != nil {
				t.Fatal(err)
			}
			cleanup := store.SetDBForTest(db, db)
			t.Cleanup(func() {
				cleanup()
				_ = db.Close()
			})
			_, err = db.Exec(`CREATE TABLE ` + tc.st.table + ` (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				user_id TEXT NOT NULL UNIQUE,
				` + tc.st.chanCol + ` TEXT NOT NULL DEFAULT '',
				user_name TEXT NOT NULL DEFAULT '',
				source TEXT NOT NULL DEFAULT 'stream',
				created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
				last_session_id TEXT NOT NULL DEFAULT ''
			)`)
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.st.upsert("u1", "c0", "N", sourceManual); err != nil {
				t.Fatal(err)
			}
			if err := tc.st.upsert("u1", "c1", "N2", "stream"); err != nil {
				t.Fatal(err)
			}
			rows, err := tc.st.list()
			if err != nil || len(rows) != 1 {
				t.Fatalf("rows=%v err=%v", rows, err)
			}
			if rows[0].ChannelID != "c1" || rows[0].UserName != "N2" {
				t.Errorf("character columns must be updated: %+v", rows[0])
			}
			if gotManual := rows[0].Source == sourceManual; gotManual != tc.keep {
				t.Errorf("source=%q, manual preserved = %v, want %v", rows[0].Source, gotManual, tc.keep)
			}
		})
	}
}
