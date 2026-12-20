package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPathGuardBlocksTraversalAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(root, "escape.txt")
	if err := os.Symlink(secret, escapeLink); err != nil {
		t.Fatal(err)
	}

	pg, err := NewPathGuard([]string{root})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := pg.Resolve(filepath.Join(root, "ok.txt")); err != nil {
		t.Fatalf("expected inside path to succeed, got %v", err)
	}
	if _, err := pg.Resolve(filepath.Join(root, "..", "outside.txt")); err == nil {
		t.Fatal("expected .. traversal to be blocked")
	}
	if _, err := pg.Resolve(escapeLink); err == nil {
		t.Fatal("expected symlink escape to be blocked")
	}
}

func TestEngineDualToolFlowAndReadOnlyKillSwitch(t *testing.T) {
	root := t.TempDir()
	cfgPath := filepath.Join(root, "config.json")
	auditPath := filepath.Join(root, "audit.jsonl")

	cfg := DefaultConfig()
	cfg.AllowedRoots = []string{root}
	engine, err := NewEngine(cfg, cfgPath, auditPath)
	if err != nil {
		t.Fatal(err)
	}

	// Verify strictly 2 tools exposed.
	tools := engine.ToolsList()
	if len(tools) != 2 || tools[0].Name != "local_read" || tools[1].Name != "local_write" {
		t.Fatalf("expected strictly 2 tools (local_read, local_write), got %+v", tools)
	}
	if !tools[0].Annotations.ReadOnlyHint || tools[1].Annotations.ReadOnlyHint {
		t.Fatalf("unexpected readOnlyHint annotations: %+v", tools)
	}

	ctx := context.Background()
	target := filepath.Join(root, "hello.txt")

	// 1. write_file
	res := callTool(t, engine, ctx, "local_write", "write_file", map[string]any{
		"path":    target,
		"content": "line1\nfoo\nline3\n",
	})
	if res.IsError {
		t.Fatalf("write_file failed: %s", res.Content[0].Text)
	}

	// 2. batch_edit + verify_cmds
	verifyHello := "grep -q bar hello.txt"
	if runtime.GOOS == "windows" {
		verifyHello = `if (-not (Select-String -Quiet -Path hello.txt -Pattern 'bar')) { exit 1 }`
	}
	res = callTool(t, engine, ctx, "local_write", "batch_edit", map[string]any{
		"edits": []map[string]any{
			{"path": target, "old_text": "foo", "new_text": "bar"},
		},
		"cwd":         root,
		"verify_cmds": []string{verifyHello},
	})
	if res.IsError {
		t.Fatalf("batch_edit failed: %s", res.Content[0].Text)
	}

	// 3. read_files
	res = callTool(t, engine, ctx, "local_read", "read_files", map[string]any{
		"paths": []string{target},
	})
	if res.IsError || !strings.Contains(res.Content[0].Text, "2: bar") {
		t.Fatalf("read_files unexpected result: %+v", res)
	}

	// 4. readonly kill-switch blocks local_write but keeps local_read working
	if err := engine.SetReadOnly(true); err != nil {
		t.Fatal(err)
	}
	res = callTool(t, engine, ctx, "local_write", "write_file", map[string]any{
		"path":    target,
		"content": "should-fail",
	})
	if !res.IsError {
		t.Fatal("expected local_write to be blocked when readonly_mode=true")
	}
	res = callTool(t, engine, ctx, "local_read", "tree", map[string]any{"path": root})
	if res.IsError {
		t.Fatalf("expected local_read to keep working in readonly_mode, got %s", res.Content[0].Text)
	}
}

func TestDaemonHTTPAuthAndMCP(t *testing.T) {
	root := t.TempDir()
	cfg := DefaultConfig()
	cfg.AllowedRoots = []string{root}
	engine, err := NewEngine(cfg, "", filepath.Join(root, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	token := "test-secret-token-12345678901234567890"
	mux := newDaemonMux(engine, token)

	// Unauthenticated request rejected.
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Authenticated tools/list succeeds.
	req = httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var rpcResp JSONRPCResponse
	if err := json.NewDecoder(rec.Body).Decode(&rpcResp); err != nil {
		t.Fatal(err)
	}
	if rpcResp.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", rpcResp.Error)
	}

	// Authenticated /admin/readonly toggles kill-switch live.
	req = httptest.NewRequest(http.MethodPost, "/admin/readonly", strings.NewReader(`{"enabled":true}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !engine.IsReadOnly() {
		t.Fatalf("expected readonly toggle to succeed, code=%d readonly=%v", rec.Code, engine.IsReadOnly())
	}
}

func callTool(t *testing.T, e *Engine, ctx context.Context, tool, action string, params map[string]any) ToolCallResult {
	t.Helper()
	args, err := json.Marshal(map[string]any{
		"action": action,
		"params": params,
	})
	if err != nil {
		t.Fatal(err)
	}
	return e.dispatchTool(ctx, ToolCallParams{Name: tool, Arguments: args})
}

func TestApplyChangesAndRollbackOnVerifyFail(t *testing.T) {
	root := t.TempDir()
	cfg := DefaultConfig()
	cfg.AllowedRoots = []string{root}
	engine, err := NewEngine(cfg, "", filepath.Join(root, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx := context.Background()

	origFile := filepath.Join(root, "a.txt")
	delFile := filepath.Join(root, "obsolete.txt")
	if err := os.WriteFile(origFile, []byte("hello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(delFile, []byte("delete me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	createdFile := filepath.Join(root, "new.txt")
	renamedFile := filepath.Join(root, "a_renamed.txt")

	// 1. Atomic create + edit + rename + delete + verify_cmds.
	verifyApply := "grep -q gemini a_renamed.txt && test -f new.txt && test ! -f obsolete.txt"
	if runtime.GOOS == "windows" {
		verifyApply = `if (-not ((Select-String -Quiet -Path a_renamed.txt -Pattern 'gemini') -and (Test-Path new.txt) -and (-not (Test-Path obsolete.txt)))) { exit 1 }`
	}
	res := callTool(t, engine, ctx, "local_write", "apply_changes", map[string]any{
		"changes": []map[string]any{
			{"op": "create", "path": createdFile, "content": "created\n"},
			{"op": "edit", "path": origFile, "old_text": "world", "new_text": "gemini"},
			{"op": "rename", "path": origFile, "new_path": renamedFile},
			{"op": "delete", "path": delFile},
		},
		"cwd":         root,
		"verify_cmds": []string{verifyApply},
	})
	if res.IsError {
		t.Fatalf("apply_changes failed: %s", res.Content[0].Text)
	}
	if _, err := os.Stat(origFile); !os.IsNotExist(err) {
		t.Fatalf("expected original file to be renamed away")
	}
	got, err := os.ReadFile(renamedFile)
	if err != nil || string(got) != "hello gemini\n" {
		t.Fatalf("unexpected renamed file content: %q err=%v", string(got), err)
	}

	// 2. Rollback on verify failure restores edited files and removes newly created files.
	tempNew := filepath.Join(root, "should_rollback.txt")
	res = callTool(t, engine, ctx, "local_write", "apply_changes", map[string]any{
		"changes": []map[string]any{
			{"op": "create", "path": tempNew, "content": "transient"},
			{"op": "edit", "path": renamedFile, "old_text": "gemini", "new_text": "broken"},
		},
		"cwd":                     root,
		"verify_cmds":             []string{"exit 1"},
		"rollback_on_verify_fail": true,
	})
	if res.IsError {
		t.Fatalf("expected structured rollback response, got error: %s", res.Content[0].Text)
	}
	if !strings.Contains(res.Content[0].Text, `"rolled_back": true`) {
		t.Fatalf("expected rolled_back=true in response: %s", res.Content[0].Text)
	}
	if _, err := os.Stat(tempNew); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed on rollback", tempNew)
	}
	got, err = os.ReadFile(renamedFile)
	if err != nil || string(got) != "hello gemini\n" {
		t.Fatalf("expected %s to be restored to original content, got %q", renamedFile, string(got))
	}
}

func TestBackgroundTaskLifecycle(t *testing.T) {
	root := t.TempDir()
	cfg := DefaultConfig()
	cfg.AllowedRoots = []string{root}
	engine, err := NewEngine(cfg, "", filepath.Join(root, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx := context.Background()

	// 1. Short task runs to completion and captures stdout/stderr.
	shortCmd := "echo out-line && echo err-line >&2"
	longCmd := "sleep 30"
	if runtime.GOOS == "windows" {
		shortCmd = `Write-Output "out-line"; [Console]::Error.WriteLine("err-line")`
		longCmd = `Start-Sleep -Seconds 30`
	}
	res := callTool(t, engine, ctx, "local_write", "task_start", map[string]any{
		"cwd":     root,
		"name":    "echo-test",
		"command": shortCmd,
	})
	if res.IsError {
		t.Fatalf("task_start failed: %s", res.Content[0].Text)
	}
	var startInfo map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &startInfo); err != nil {
		t.Fatal(err)
	}
	taskID := startInfo["task_id"].(string)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := callTool(t, engine, ctx, "local_read", "task_status", map[string]any{"task_id": taskID})
		if strings.Contains(st.Content[0].Text, `"status": "completed"`) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	logs := callTool(t, engine, ctx, "local_read", "task_logs", map[string]any{
		"task_id":    taskID,
		"tail_lines": 20,
	})
	if logs.IsError || !strings.Contains(logs.Content[0].Text, "out-line") || !strings.Contains(logs.Content[0].Text, "err-line") {
		t.Fatalf("unexpected task_logs: %+v", logs)
	}

	// 2. Long-running task can be stopped cleanly.
	res = callTool(t, engine, ctx, "local_write", "task_start", map[string]any{
		"cwd":     root,
		"command": longCmd,
	})
	if res.IsError {
		t.Fatalf("long task_start failed: %s", res.Content[0].Text)
	}
	var longInfo map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &longInfo); err != nil {
		t.Fatal(err)
	}
	longID := longInfo["task_id"].(string)

	stopRes := callTool(t, engine, ctx, "local_write", "task_stop", map[string]any{"task_id": longID})
	if stopRes.IsError || !strings.Contains(stopRes.Content[0].Text, `"status": "stopped"`) {
		t.Fatalf("expected stopped status, got: %+v", stopRes)
	}
}

func TestExtraEnvAndGitSafetyGuard(t *testing.T) {
	root := t.TempDir()
	cfg := DefaultConfig()
	cfg.AllowedRoots = []string{root}
	cfg.ExtraPaths = []string{"/opt/custom-toolchain/bin"}
	cfg.ExtraEnv = map[string]string{"GEMINI_GO_TEST_ENV": "enabled"}
	engine, err := NewEngine(cfg, "", filepath.Join(root, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx := context.Background()

	envCmd := `echo "$GEMINI_GO_TEST_ENV|$PATH"`
	wantSubstr := "enabled|/opt/custom-toolchain/bin:"
	if runtime.GOOS == "windows" {
		envCmd = `Write-Output "$env:GEMINI_GO_TEST_ENV|$env:PATH"`
		wantSubstr = "enabled|/opt/custom-toolchain/bin;"
	}
	res := callTool(t, engine, ctx, "local_write", "shell_batch", map[string]any{
		"cwd":      root,
		"commands": []string{envCmd},
	})
	if res.IsError {
		t.Fatalf("shell_batch failed: %s", res.Content[0].Text)
	}
	if !strings.Contains(res.Content[0].Text, wantSubstr) {
		t.Fatalf("expected extra_env and extra_paths in output, got: %s", res.Content[0].Text)
	}

	for _, dangerous := range []string{"git push origin main --force", "git reset --hard HEAD~1"} {
		blocked := callTool(t, engine, ctx, "local_write", "shell_batch", map[string]any{
			"cwd":      root,
			"commands": []string{dangerous},
		})
		if !blocked.IsError {
			t.Fatalf("expected %q to be blocked by deny_command_patterns", dangerous)
		}
	}
}
