package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (e *Engine) handleWrite(ctx context.Context, action string, raw json.RawMessage) (string, error) {
	switch action {
	case "write_file":
		return e.actionWriteFile(raw)
	case "batch_edit":
		return e.actionBatchEdit(ctx, raw)
	case "apply_changes":
		return e.actionApplyChanges(ctx, raw)
	case "shell_batch":
		return e.actionShellBatch(ctx, raw)
	case "task_start":
		return e.actionTaskStart(raw)
	case "task_stop":
		return e.actionTaskStop(raw)
	default:
		return "", fmt.Errorf("unknown local_write action %q (valid: write_file, batch_edit, apply_changes, shell_batch, task_start, task_stop)", action)
	}
}

type writeFileParams struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (e *Engine) actionWriteFile(raw json.RawMessage) (string, error) {
	var p writeFileParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	resolved, err := e.pathGuard.Resolve(p.Path)
	if err != nil {
		return "", err
	}
	if err := atomicWriteFile(resolved, []byte(p.Content)); err != nil {
		return "", err
	}
	return mustJSON(map[string]any{
		"path":  resolved,
		"bytes": len(p.Content),
		"ok":    true,
	}), nil
}

type editItem struct {
	Path       string `json:"path"`
	OldText    string `json:"old_text"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all"`
}

type batchEditParams struct {
	Edits      []editItem `json:"edits"`
	Cwd        string     `json:"cwd"`
	VerifyCmds []string   `json:"verify_cmds"`
	TimeoutSec int        `json:"timeout_sec"`
}

func (e *Engine) actionBatchEdit(ctx context.Context, raw json.RawMessage) (string, error) {
	var p batchEditParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if len(p.Edits) == 0 {
		return "", fmt.Errorf("batch_edit requires at least one edit")
	}

	// Phase 1: Validate and compute all resulting file contents in memory before writing anything.
	originals := make(map[string][]byte)
	staged := make(map[string]string)
	order := make([]string, 0, len(p.Edits))
	seen := make(map[string]struct{})
	counts := make(map[string]int)

	for i, ed := range p.Edits {
		resolved, err := e.pathGuard.Resolve(ed.Path)
		if err != nil {
			return "", fmt.Errorf("edit[%d]: %w", i, err)
		}
		if ed.OldText == "" {
			return "", fmt.Errorf("edit[%d] (%s): old_text must not be empty", i, resolved)
		}
		cur, ok := staged[resolved]
		if !ok {
			data, err := os.ReadFile(resolved)
			if err != nil {
				return "", fmt.Errorf("edit[%d] (%s): %w", i, resolved, err)
			}
			originals[resolved] = data
			cur = string(data)
			if _, exists := seen[resolved]; !exists {
				seen[resolved] = struct{}{}
				order = append(order, resolved)
			}
		}
		n := strings.Count(cur, ed.OldText)
		if n == 0 {
			return "", fmt.Errorf("edit[%d] (%s): old_text not found", i, resolved)
		}
		if !ed.ReplaceAll && n > 1 {
			return "", fmt.Errorf("edit[%d] (%s): old_text matched %d times (set replace_all=true or provide more context)", i, resolved, n)
		}
		if ed.ReplaceAll {
			cur = strings.ReplaceAll(cur, ed.OldText, ed.NewText)
			counts[resolved] += n
		} else {
			cur = strings.Replace(cur, ed.OldText, ed.NewText, 1)
			counts[resolved]++
		}
		staged[resolved] = cur
	}

	// Phase 2: Atomic write with LIFO rollback on any write failure.
	written := make([]string, 0, len(order))
	for _, path := range order {
		if err := atomicWriteFile(path, []byte(staged[path])); err != nil {
			for j := len(written) - 1; j >= 0; j-- {
				_ = atomicWriteFile(written[j], originals[written[j]])
			}
			return "", fmt.Errorf("write failed on %s (rolled back %d files): %w", path, len(written), err)
		}
		written = append(written, path)
	}

	resp := map[string]any{
		"ok":           true,
		"files_edited": len(written),
		"replacements": counts,
	}

	// Optional verification commands in the same tool call.
	if len(p.VerifyCmds) > 0 {
		cwd := p.Cwd
		if cwd == "" {
			cwd = filepath.Dir(order[0])
		}
		verifyRes, err := e.runShellBatch(ctx, shellBatchParams{
			Cwd:         cwd,
			Commands:    p.VerifyCmds,
			TimeoutSec:  p.TimeoutSec,
			StopOnError: true,
		})
		if err != nil {
			return "", err
		}
		resp["verify"] = verifyRes
	}
	return mustJSON(resp), nil
}

type changeOp struct {
	Op         string `json:"op"` // write, create, edit, delete, rename
	Path       string `json:"path"`
	Content    string `json:"content"`
	OldText    string `json:"old_text"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all"`
	NewPath    string `json:"new_path"`
}

type applyChangesParams struct {
	Changes             []changeOp `json:"changes"`
	Cwd                 string     `json:"cwd"`
	VerifyCmds          []string   `json:"verify_cmds"`
	RollbackOnVerifyFail bool      `json:"rollback_on_verify_fail"`
	TimeoutSec          int        `json:"timeout_sec"`
}

type fileSnapshot struct {
	existed bool
	data    []byte
}

type vfsState struct {
	exists bool
	data   []byte
}

func (e *Engine) actionApplyChanges(ctx context.Context, raw json.RawMessage) (string, error) {
	var p applyChangesParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if len(p.Changes) == 0 {
		return "", fmt.Errorf("apply_changes requires at least one change")
	}

	originals := make(map[string]fileSnapshot)
	vfs := make(map[string]*vfsState)
	order := make([]string, 0, len(p.Changes))
	seen := make(map[string]struct{})

	loadPath := func(resolved string) (*vfsState, error) {
		if st, ok := vfs[resolved]; ok {
			return st, nil
		}
		info, err := os.Stat(resolved)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				originals[resolved] = fileSnapshot{existed: false}
				st := &vfsState{exists: false}
				vfs[resolved] = st
				if _, ok := seen[resolved]; !ok {
					seen[resolved] = struct{}{}
					order = append(order, resolved)
				}
				return st, nil
			}
			return nil, err
		}
		if info.IsDir() {
			return nil, fmt.Errorf("path %s is a directory", resolved)
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return nil, err
		}
		originals[resolved] = fileSnapshot{existed: true, data: data}
		cp := make([]byte, len(data))
		copy(cp, data)
		st := &vfsState{exists: true, data: cp}
		vfs[resolved] = st
		if _, ok := seen[resolved]; !ok {
			seen[resolved] = struct{}{}
			order = append(order, resolved)
		}
		return st, nil
	}

	opCounts := map[string]int{}

	// Phase 1: Validate and simulate all operations in memory.
	for i, ch := range p.Changes {
		op := strings.ToLower(strings.TrimSpace(ch.Op))
		resolved, err := e.pathGuard.Resolve(ch.Path)
		if err != nil {
			return "", fmt.Errorf("change[%d] (%s): %w", i, op, err)
		}
		switch op {
		case "write", "create":
			st, err := loadPath(resolved)
			if err != nil {
				return "", fmt.Errorf("change[%d] (%s %s): %w", i, op, resolved, err)
			}
			if op == "create" && st.exists {
				return "", fmt.Errorf("change[%d] (create %s): file already exists", i, resolved)
			}
			st.exists = true
			st.data = []byte(ch.Content)
			opCounts[op]++

		case "edit":
			if ch.OldText == "" {
				return "", fmt.Errorf("change[%d] (edit %s): old_text must not be empty", i, resolved)
			}
			st, err := loadPath(resolved)
			if err != nil {
				return "", fmt.Errorf("change[%d] (edit %s): %w", i, resolved, err)
			}
			if !st.exists {
				return "", fmt.Errorf("change[%d] (edit %s): file does not exist", i, resolved)
			}
			cur := string(st.data)
			n := strings.Count(cur, ch.OldText)
			if n == 0 {
				return "", fmt.Errorf("change[%d] (edit %s): old_text not found", i, resolved)
			}
			if !ch.ReplaceAll && n > 1 {
				return "", fmt.Errorf("change[%d] (edit %s): old_text matched %d times (set replace_all=true or provide more context)", i, resolved, n)
			}
			if ch.ReplaceAll {
				cur = strings.ReplaceAll(cur, ch.OldText, ch.NewText)
			} else {
				cur = strings.Replace(cur, ch.OldText, ch.NewText, 1)
			}
			st.data = []byte(cur)
			opCounts["edit"]++

		case "delete":
			st, err := loadPath(resolved)
			if err != nil {
				return "", fmt.Errorf("change[%d] (delete %s): %w", i, resolved, err)
			}
			if !st.exists {
				return "", fmt.Errorf("change[%d] (delete %s): file does not exist", i, resolved)
			}
			st.exists = false
			st.data = nil
			opCounts["delete"]++

		case "rename":
			dst, err := e.pathGuard.Resolve(ch.NewPath)
			if err != nil {
				return "", fmt.Errorf("change[%d] (rename new_path): %w", i, err)
			}
			srcSt, err := loadPath(resolved)
			if err != nil {
				return "", fmt.Errorf("change[%d] (rename %s): %w", i, resolved, err)
			}
			if !srcSt.exists {
				return "", fmt.Errorf("change[%d] (rename %s): source file does not exist", i, resolved)
			}
			dstSt, err := loadPath(dst)
			if err != nil {
				return "", fmt.Errorf("change[%d] (rename %s): %w", i, dst, err)
			}
			if dstSt.exists {
				return "", fmt.Errorf("change[%d] (rename %s -> %s): destination already exists", i, resolved, dst)
			}
			cp := make([]byte, len(srcSt.data))
			copy(cp, srcSt.data)
			dstSt.exists = true
			dstSt.data = cp
			srcSt.exists = false
			srcSt.data = nil
			opCounts["rename"]++

		default:
			return "", fmt.Errorf("change[%d]: unknown op %q (valid: write, create, edit, delete, rename)", i, ch.Op)
		}
	}

	rollback := func(paths []string) {
		for j := len(paths) - 1; j >= 0; j-- {
			path := paths[j]
			orig := originals[path]
			if orig.existed {
				_ = atomicWriteFile(path, orig.data)
			} else {
				_ = os.Remove(path)
			}
		}
	}

	// Phase 2: Commit staged state to disk with LIFO rollback on any error.
	applied := make([]string, 0, len(order))
	for _, path := range order {
		st := vfs[path]
		if st.exists {
			if err := atomicWriteFile(path, st.data); err != nil {
				rollback(applied)
				return "", fmt.Errorf("commit failed on %s (rolled back %d paths): %w", path, len(applied), err)
			}
		} else {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				rollback(applied)
				return "", fmt.Errorf("delete failed on %s (rolled back %d paths): %w", path, len(applied), err)
			}
		}
		applied = append(applied, path)
	}

	resp := map[string]any{
		"ok":            true,
		"paths_touched": len(applied),
		"ops":           opCounts,
		"rolled_back":   false,
	}

	// Phase 3: Optional verification commands with optional rollback on failure.
	if len(p.VerifyCmds) > 0 {
		cwd := p.Cwd
		if cwd == "" && len(order) > 0 {
			cwd = filepath.Dir(order[0])
		}
		verifyRes, err := e.runShellBatch(ctx, shellBatchParams{
			Cwd:         cwd,
			Commands:    p.VerifyCmds,
			TimeoutSec:  p.TimeoutSec,
			StopOnError: true,
		})
		if err != nil {
			if p.RollbackOnVerifyFail {
				rollback(applied)
				return "", fmt.Errorf("verify command error (rolled back %d paths): %w", len(applied), err)
			}
			return "", err
		}
		resp["verify"] = verifyRes
		if allOK, _ := verifyRes["all_ok"].(bool); !allOK && p.RollbackOnVerifyFail {
			rollback(applied)
			resp["ok"] = false
			resp["rolled_back"] = true
		}
	}

	return mustJSON(resp), nil
}

type shellBatchParams struct {
	Cwd         string   `json:"cwd"`
	Commands    []string `json:"commands"`
	TimeoutSec  int      `json:"timeout_sec"`
	StopOnError bool     `json:"stop_on_error"`
}

func (e *Engine) actionShellBatch(ctx context.Context, raw json.RawMessage) (string, error) {
	p := shellBatchParams{StopOnError: true}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	res, err := e.runShellBatch(ctx, p)
	if err != nil {
		return "", err
	}
	return mustJSON(res), nil
}

func (e *Engine) runShellBatch(ctx context.Context, p shellBatchParams) (map[string]any, error) {
	if len(p.Commands) == 0 {
		return nil, fmt.Errorf("shell_batch requires at least one command")
	}
	cwd := p.Cwd
	if cwd == "" && len(e.cfg.AllowedRoots) > 0 {
		cwd = e.cfg.AllowedRoots[0]
	}
	resolvedCwd, err := e.pathGuard.Resolve(cwd)
	if err != nil {
		return nil, err
	}
	for _, c := range p.Commands {
		if err := e.cmdGuard.Check(c); err != nil {
			return nil, fmt.Errorf("command %q rejected: %w", c, err)
		}
	}
	timeout := p.TimeoutSec
	if timeout <= 0 {
		timeout = e.cfg.DefaultTimeoutSec
	}

	env := e.buildCmdEnv()
	results := make([]map[string]any, 0, len(p.Commands))
	allOK := true
	for _, c := range p.Commands {
		cmdCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		r := runSingleShell(cmdCtx, resolvedCwd, c, env)
		cancel()
		results = append(results, r)
		if exitCode, _ := r["exit_code"].(int); exitCode != 0 {
			allOK = false
			if p.StopOnError {
				break
			}
		}
	}
	return map[string]any{
		"cwd":     resolvedCwd,
		"all_ok":  allOK,
		"results": results,
	}, nil
}

type taskStartParams struct {
	Cwd        string `json:"cwd"`
	Command    string `json:"command"`
	Name       string `json:"name"`
	TimeoutSec int    `json:"timeout_sec"`
}

func (e *Engine) actionTaskStart(raw json.RawMessage) (string, error) {
	var p taskStartParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if strings.TrimSpace(p.Command) == "" {
		return "", fmt.Errorf("task_start requires 'command'")
	}
	cwd := p.Cwd
	if cwd == "" && len(e.cfg.AllowedRoots) > 0 {
		cwd = e.cfg.AllowedRoots[0]
	}
	resolvedCwd, err := e.pathGuard.Resolve(cwd)
	if err != nil {
		return "", err
	}
	if err := e.cmdGuard.Check(p.Command); err != nil {
		return "", fmt.Errorf("command %q rejected: %w", p.Command, err)
	}
	task, err := e.tasks.Start(resolvedCwd, p.Command, p.Name, p.TimeoutSec, e.buildCmdEnv())
	if err != nil {
		return "", err
	}
	return mustJSON(task.summary()), nil
}

type taskStopParams struct {
	TaskID string `json:"task_id"`
}

func (e *Engine) actionTaskStop(raw json.RawMessage) (string, error) {
	var p taskStopParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if p.TaskID == "" {
		return "", fmt.Errorf("task_stop requires 'task_id'")
	}
	res, err := e.tasks.Stop(p.TaskID)
	if err != nil {
		return "", err
	}
	return mustJSON(res), nil
}

func runSingleShell(ctx context.Context, cwd, command string, env []string) map[string]any {
	start := time.Now()
	cmd := newShellCommand(command)
	cmd.Dir = cwd
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return map[string]any{
			"command":   command,
			"exit_code": -1,
			"stderr":    err.Error(),
		}
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-done:
	case <-ctx.Done():
		timedOut = true
		if cmd.Process != nil {
			killProcessTree(cmd.Process.Pid)
		}
		waitErr = <-done
	}

	exitCode := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return map[string]any{
		"command":     command,
		"exit_code":   exitCode,
		"timed_out":   timedOut,
		"duration_ms": time.Since(start).Milliseconds(),
		"stdout":      truncateStr(stdout.String(), MaxOutputBytes/2),
		"stderr":      truncateStr(stderr.String(), MaxOutputBytes/4),
	}
}

func (e *Engine) buildCmdEnv() []string {
	e.mu.RLock()
	extraPaths := append([]string(nil), e.cfg.ExtraPaths...)
	extraEnv := make(map[string]string, len(e.cfg.ExtraEnv))
	for k, v := range e.cfg.ExtraEnv {
		extraEnv[k] = v
	}
	e.mu.RUnlock()

	base := enrichPath(os.Environ(), extraPaths)
	if len(extraEnv) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(extraEnv))
	seen := make(map[string]struct{}, len(extraEnv))
	for _, kv := range base {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			k := kv[:idx]
			if v, ok := extraEnv[k]; ok {
				out = append(out, k+"="+v)
				seen[k] = struct{}{}
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range extraEnv {
		if _, ok := seen[k]; !ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func enrichPath(env []string, extraPaths []string) []string {
	parts := make([]string, 0, len(extraPaths)+4)
	for _, p := range extraPaths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			parts = append(parts, expandHome(trimmed))
		}
	}
	if runtime.GOOS == "windows" {
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			parts = append(parts, filepath.Join(localApp, "gemini-go", "bin"))
		}
	} else {
		parts = append(parts,
			"/opt/homebrew/bin",
			"/usr/local/go/bin",
			"/usr/local/bin",
			filepath.Join(homeDir(), ".local", "bin"),
		)
	}
	if len(parts) == 0 {
		return env
	}
	sep := string(os.PathListSeparator)
	prefix := strings.Join(parts, sep)
	out := make([]string, 0, len(env)+1)
	found := false
	for _, kv := range env {
		if idx := strings.IndexByte(kv, '='); idx > 0 && strings.EqualFold(kv[:idx], "PATH") {
			key := kv[:idx]
			out = append(out, key+"="+prefix+sep+kv[idx+1:])
			found = true
		} else {
			out = append(out, kv)
		}
	}
	if !found {
		if runtime.GOOS == "windows" {
			out = append(out, "PATH="+prefix)
		} else {
			out = append(out, "PATH="+prefix+":/usr/bin:/bin")
		}
	}
	return out
}

func atomicWriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	tmp := fmt.Sprintf("%s.gemini-go-%d.tmp", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
