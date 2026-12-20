package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type PathGuard struct {
	roots []string
}

func NewPathGuard(rawRoots []string) (*PathGuard, error) {
	var resolved []string
	for _, r := range rawRoots {
		if strings.TrimSpace(r) == "" {
			continue
		}
		expanded := expandHome(r)
		abs, err := filepath.Abs(expanded)
		if err != nil {
			return nil, fmt.Errorf("invalid allowed root %q: %w", r, err)
		}
		if realPath, err := filepath.EvalSymlinks(abs); err == nil {
			abs = realPath
		}
		resolved = append(resolved, filepath.Clean(abs))
	}
	return &PathGuard{roots: resolved}, nil
}

func expandHome(p string) string {
	if p == "~" {
		return homeDir()
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(homeDir(), p[2:])
	}
	return p
}

// Resolve validates that target resolves inside one of the configured allowed_roots.
// For non-existent paths (e.g. new files), it resolves the deepest existing ancestor.
func (pg *PathGuard) Resolve(target string) (string, error) {
	if len(pg.roots) == 0 {
		return "", errors.New("no allowed_roots configured (fail-closed)")
	}
	if strings.TrimSpace(target) == "" {
		return "", errors.New("path is required")
	}
	expanded := expandHome(target)
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", fmt.Errorf("invalid path %q: %w", target, err)
	}
	resolved, err := resolveDeepestExisting(abs)
	if err != nil {
		return "", fmt.Errorf("cannot resolve path %q: %w", target, err)
	}
	for _, root := range pg.roots {
		if isSubPath(root, resolved) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("path %q (resolved: %q) is outside allowed_roots", target, resolved)
}

func resolveDeepestExisting(abs string) (string, error) {
	clean := filepath.Clean(abs)
	if realPath, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(realPath), nil
	}
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, nil
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if realParent, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{realParent}, tail...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
	}
}

func isSubPath(root, target string) bool {
	if target == root {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(root, sep) {
		root += sep
	}
	return strings.HasPrefix(target, root)
}

type CommandGuard struct {
	deny []*regexp.Regexp
}

func NewCommandGuard(patterns []string) (*CommandGuard, error) {
	var compiled []*regexp.Regexp
	for _, p := range patterns {
		if strings.TrimSpace(p) == "" {
			continue
		}
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("invalid deny_command_patterns regex %q: %w", p, err)
		}
		compiled = append(compiled, re)
	}
	return &CommandGuard{deny: compiled}, nil
}

func (cg *CommandGuard) Check(cmd string) error {
	for _, re := range cg.deny {
		if re.MatchString(cmd) {
			return fmt.Errorf("command blocked by deny_command_patterns (%s)", re.String())
		}
	}
	return nil
}

type AuditEvent struct {
	Timestamp  string `json:"ts"`
	Tool       string `json:"tool"`
	Action     string `json:"action"`
	Decision   string `json:"decision"`
	DurationMs int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

type AuditLogger struct {
	mu      sync.Mutex
	enabled bool
	path    string
}

func NewAuditLogger(path string, enabled bool) *AuditLogger {
	return &AuditLogger{
		enabled: enabled,
		path:    path,
	}
}

func (a *AuditLogger) Log(ev AuditEvent) {
	if !a.enabled {
		return
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return
	}
	line = append(line, '\n')

	a.mu.Lock()
	defer a.mu.Unlock()
	_ = os.MkdirAll(filepath.Dir(a.path), 0o700)
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(line)
}
