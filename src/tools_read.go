package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var defaultSkipDirs = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"target":       {},
	".godot":       {},
	".venv":        {},
	"__pycache__":  {},
	".next":        {},
	"dist":         {},
	"build":        {},
}

func (e *Engine) handleRead(ctx context.Context, action string, raw json.RawMessage) (string, error) {
	switch action {
	case "describe":
		return describeActions(), nil
	case "tree":
		return e.actionTree(raw)
	case "read_files":
		return e.actionReadFiles(raw)
	case "search":
		return e.actionSearch(ctx, raw)
	case "git_status":
		return e.actionGitStatus(ctx, raw)
	case "task_status":
		return e.actionTaskStatus(raw)
	case "task_logs":
		return e.actionTaskLogs(raw)
	default:
		return "", fmt.Errorf("unknown local_read action %q (valid: describe, tree, read_files, search, git_status, task_status, task_logs)", action)
	}
}

func describeActions() string {
	docs := map[string]any{
		"local_read": map[string]any{
			"describe":    "No params. Returns schema documentation for all actions.",
			"tree":        `{"path": "/abs/dir", "max_depth": 3, "include_hidden": false, "max_entries": 300}`,
			"read_files":  `{"files": [{"path": "/abs/file", "start_line": 1, "end_line": 200}]} OR {"paths": ["/abs/a", "/abs/b"]}`,
			"search":      `{"path": "/abs/dir", "query": "pattern", "glob": "*.go", "is_regex": false, "max_results": 80}`,
			"git_status":  `{"path": "/abs/repo", "include_diff": false, "staged": false}`,
			"task_status": `{"task_id": "task-1"} (omit task_id to list all background tasks)`,
			"task_logs":   `{"task_id": "task-1", "tail_lines": 100}`,
		},
		"local_write": map[string]any{
			"write_file":    `{"path": "/abs/file", "content": "..."}`,
			"batch_edit":    `{"edits": [{"path": "/abs/file", "old_text": "...", "new_text": "...", "replace_all": false}], "cwd": "/abs/dir", "verify_cmds": ["go test ./..."]}`,
			"apply_changes": `{"changes": [{"op": "write|create|edit|delete|rename", "path": "/abs/file", "content": "...", "old_text": "...", "new_text": "...", "replace_all": false, "new_path": "/abs/new"}], "cwd": "/abs/dir", "verify_cmds": ["go test ./..."], "rollback_on_verify_fail": false, "timeout_sec": 60}`,
			"shell_batch":   `{"cwd": "/abs/dir", "commands": ["go build .", "go test ./..."], "timeout_sec": 60, "stop_on_error": true}`,
			"task_start":    `{"cwd": "/abs/dir", "command": "go test -v ./...", "name": "optional-label", "timeout_sec": 600}`,
			"task_stop":     `{"task_id": "task-1"}`,
		},
	}
	return mustJSON(docs)
}

type treeParams struct {
	Path          string `json:"path"`
	MaxDepth      int    `json:"max_depth"`
	IncludeHidden bool   `json:"include_hidden"`
	MaxEntries    int    `json:"max_entries"`
}

func (e *Engine) actionTree(raw json.RawMessage) (string, error) {
	var p treeParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return "", err
		}
	}
	if p.Path == "" && len(e.cfg.AllowedRoots) > 0 {
		p.Path = e.cfg.AllowedRoots[0]
	}
	if p.MaxDepth <= 0 {
		p.MaxDepth = 3
	}
	if p.MaxEntries <= 0 {
		p.MaxEntries = 300
	}
	root, err := e.pathGuard.Resolve(p.Path)
	if err != nil {
		return "", err
	}

	var entries []string
	truncated := false
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		depth := strings.Count(rel, string(filepath.Separator)) + 1
		name := d.Name()
		if !p.IncludeHidden && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if _, skip := defaultSkipDirs[name]; skip {
				return filepath.SkipDir
			}
		}
		if depth > p.MaxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if len(entries) >= p.MaxEntries {
			truncated = true
			return fs.SkipAll
		}
		if d.IsDir() {
			entries = append(entries, rel+"/")
		} else {
			entries = append(entries, rel)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return mustJSON(map[string]any{
		"root":      root,
		"count":     len(entries),
		"truncated": truncated,
		"entries":   entries,
	}), nil
}

type readFileSpec struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

type readFilesParams struct {
	Paths []string       `json:"paths"`
	Files []readFileSpec `json:"files"`
}

func (e *Engine) actionReadFiles(raw json.RawMessage) (string, error) {
	var p readFilesParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	specs := p.Files
	for _, path := range p.Paths {
		specs = append(specs, readFileSpec{Path: path})
	}
	if len(specs) == 0 {
		return "", fmt.Errorf("read_files requires 'files' or 'paths'")
	}
	if len(specs) > 20 {
		return "", fmt.Errorf("read_files supports at most 20 files per call (got %d)", len(specs))
	}

	results := make([]map[string]any, 0, len(specs))
	for _, spec := range specs {
		resolved, err := e.pathGuard.Resolve(spec.Path)
		if err != nil {
			results = append(results, map[string]any{"path": spec.Path, "error": err.Error()})
			continue
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			results = append(results, map[string]any{"path": resolved, "error": err.Error()})
			continue
		}
		if bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0 {
			results = append(results, map[string]any{"path": resolved, "error": "binary file skipped"})
			continue
		}
		sum := sha256.Sum256(data)
		lines := strings.Split(string(data), "\n")
		total := len(lines)
		start := spec.StartLine
		if start <= 0 {
			start = 1
		}
		end := spec.EndLine
		if end <= 0 || end > total {
			end = total
		}
		if start > total {
			start = total + 1
		}

		var b strings.Builder
		for i := start; i <= end; i++ {
			fmt.Fprintf(&b, "%d: %s\n", i, lines[i-1])
			if b.Len() > MaxOutputBytes/2 {
				b.WriteString("... [truncated]\n")
				break
			}
		}
		results = append(results, map[string]any{
			"path":        resolved,
			"sha256":      hex.EncodeToString(sum[:]),
			"total_lines": total,
			"start_line":  start,
			"end_line":    end,
			"content":     b.String(),
		})
	}
	return mustJSON(map[string]any{"files": results}), nil
}

type searchParams struct {
	Path       string `json:"path"`
	Query      string `json:"query"`
	Glob       string `json:"glob"`
	IsRegex    bool   `json:"is_regex"`
	MaxResults int    `json:"max_results"`
}

func (e *Engine) actionSearch(ctx context.Context, raw json.RawMessage) (string, error) {
	var p searchParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if p.Query == "" {
		return "", fmt.Errorf("search requires 'query'")
	}
	if p.Path == "" && len(e.cfg.AllowedRoots) > 0 {
		p.Path = e.cfg.AllowedRoots[0]
	}
	if p.MaxResults <= 0 {
		p.MaxResults = 80
	}
	root, err := e.pathGuard.Resolve(p.Path)
	if err != nil {
		return "", err
	}

	rgPath := findExecutable("rg")
	if rgPath != "" {
		args := []string{"--line-number", "--no-heading", "--color=never"}
		if !p.IsRegex {
			args = append(args, "--fixed-strings")
		}
		if p.Glob != "" {
			args = append(args, "--glob", p.Glob)
		}
		args = append(args, "--", p.Query, root)
		cmd := exec.CommandContext(ctx, rgPath, args...)
		out, _ := cmd.Output()
		lines := splitNonEmptyLines(string(out), p.MaxResults)
		return mustJSON(map[string]any{
			"engine":  "rg",
			"root":    root,
			"count":   len(lines),
			"matches": lines,
		}), nil
	}

	// Pure-Go fallback if rg is unavailable.
	var matches []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if _, skip := defaultSkipDirs[d.Name()]; skip {
				return filepath.SkipDir
			}
			return nil
		}
		if p.Glob != "" {
			if ok, _ := filepath.Match(p.Glob, d.Name()); !ok {
				return nil
			}
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			if strings.Contains(line, p.Query) {
				matches = append(matches, fmt.Sprintf("%s:%d:%s", path, lineNo, line))
				if len(matches) >= p.MaxResults {
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	return mustJSON(map[string]any{
		"engine":  "go-fallback",
		"root":    root,
		"count":   len(matches),
		"matches": matches,
	}), nil
}

type gitStatusParams struct {
	Path        string `json:"path"`
	IncludeDiff bool   `json:"include_diff"`
	Staged      bool   `json:"staged"`
}

func (e *Engine) actionGitStatus(ctx context.Context, raw json.RawMessage) (string, error) {
	var p gitStatusParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	root, err := e.pathGuard.Resolve(p.Path)
	if err != nil {
		return "", err
	}
	statusOut, err := runGit(ctx, root, "status", "--short", "--branch")
	if err != nil {
		return "", err
	}
	res := map[string]any{
		"path":   root,
		"status": statusOut,
	}
	if p.IncludeDiff {
		args := []string{"diff"}
		if p.Staged {
			args = append(args, "--staged")
		}
		diffOut, _ := runGit(ctx, root, args...)
		res["diff"] = truncateStr(diffOut, MaxOutputBytes/2)
	}
	return mustJSON(res), nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	fullArgs := append([]string{"-c", "core.fsmonitor=false", "--no-pager"}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s failed: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func findExecutable(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"} {
		cand := filepath.Join(dir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func splitNonEmptyLines(s string, max int) []string {
	var res []string
	scanner := bufio.NewScanner(strings.NewReader(s))
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		res = append(res, line)
		if len(res) >= max {
			break
		}
	}
	return res
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n... [truncated]"
}

type taskStatusParams struct {
	TaskID string `json:"task_id"`
}

func (e *Engine) actionTaskStatus(raw json.RawMessage) (string, error) {
	var p taskStatusParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return "", err
		}
	}
	res, err := e.tasks.Status(p.TaskID)
	if err != nil {
		return "", err
	}
	return mustJSON(res), nil
}

type taskLogsParams struct {
	TaskID    string `json:"task_id"`
	TailLines int    `json:"tail_lines"`
}

func (e *Engine) actionTaskLogs(raw json.RawMessage) (string, error) {
	var p taskLogsParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", err
	}
	if p.TaskID == "" {
		return "", fmt.Errorf("task_logs requires 'task_id'")
	}
	res, err := e.tasks.Logs(p.TaskID, p.TailLines)
	if err != nil {
		return "", err
	}
	return mustJSON(res), nil
}
