package service

import (
	"testing"

	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
)

// InitDB 必须为 chat_sessions 加上 agent_avatar 列（幂等）。
func TestInitDB_AddsAgentAvatarColumn(t *testing.T) {
	testfixtures.GroupDB(t)
	var cnt int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('chat_sessions') WHERE name='agent_avatar'",
	).Scan(&cnt); err != nil {
		t.Fatalf("pragma_table_info: %v", err)
	}
	if cnt != 1 {
		t.Fatalf("agent_avatar column count = %d, want 1", cnt)
	}
}

// 重复调用 InitDB 不报错（守卫式迁移）。
func TestInitDB_AgentAvatarMigrationIdempotent(t *testing.T) {
	testfixtures.GroupDB(t)
	if err := InitDB(); err != nil {
		t.Fatalf("second InitDB: %v", err)
	}
}

// InitDB 必须给 agents 加上头像来源列（style/seed），供选择器重新打开。
func TestInitDB_AddsAgentAvatarProvenanceColumns(t *testing.T) {
	testfixtures.GroupDB(t)
	for _, col := range []string{"avatar_style", "avatar_seed"} {
		var cnt int
		if err := store.ReadDB().QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name=?", col,
		).Scan(&cnt); err != nil {
			t.Fatalf("pragma_table_info(%s): %v", col, err)
		}
		if cnt != 1 {
			t.Fatalf("%s column count = %d, want 1", col, cnt)
		}
	}
}
