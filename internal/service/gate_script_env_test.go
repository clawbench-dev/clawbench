package service

import (
	"context"
	"errors"
	"testing"

	"clawbench/internal/model"
)

// TestRunGateScript_AppWithoutWorkspaceFails 确认应用被删掉之后，它的任务
// 直接失败，而不是回落到项目根目录。
//
// 回落就是权限放宽：应用当初只拿到自己的 workspace 这一个目录，删掉应用之后
// 它反而能读整个项目——这是任何人都不想要的方向。
func TestRunGateScript_AppWithoutWorkspaceFails(t *testing.T) {
	prev := AppWorkspaceResolver
	t.Cleanup(func() { AppWorkspaceResolver = prev })

	// 应用已不在（托管器返回空串）是这里要覆盖的那一种。
	AppWorkspaceResolver = func(string) string { return "" }

	task := &model.ScheduledTask{AppID: "gone", Script: "touch should-not-exist"}
	res := runGateScript(context.Background(), task, t.TempDir(), nil, nil, nil)

	if res.Outcome != ScriptFailed {
		t.Fatalf("outcome = %v, want failed", res.Outcome)
	}
	if !errors.Is(res.Err, errAppWorkspaceUnavailable) {
		t.Fatalf("err = %v, want errAppWorkspaceUnavailable", res.Err)
	}
}

// TestRunGateScript_NoResolverFails 确认没装托管器时也不回落。
func TestRunGateScript_NoResolverFails(t *testing.T) {
	prev := AppWorkspaceResolver
	t.Cleanup(func() { AppWorkspaceResolver = prev })
	AppWorkspaceResolver = nil

	task := &model.ScheduledTask{AppID: "any", Script: "true"}
	res := runGateScript(context.Background(), task, t.TempDir(), nil, nil, nil)
	if res.Outcome != ScriptFailed {
		t.Fatalf("outcome = %v, want failed", res.Outcome)
	}
}

// TestTaskScriptWorkDir_UserTaskUsesProject 确认用户建的任务仍在项目目录里跑。
func TestTaskScriptWorkDir_UserTaskUsesProject(t *testing.T) {
	prev := AppWorkspaceResolver
	t.Cleanup(func() { AppWorkspaceResolver = prev })
	AppWorkspaceResolver = func(string) string { return "/somewhere/else" }

	project := t.TempDir()
	if got := taskScriptWorkDir(&model.ScheduledTask{}, project); got != project {
		t.Fatalf("user task workdir = %q, want the project %q", got, project)
	}
}
