package main

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultTaskTimeoutSec = 600
	maxRetainedTasks      = 32
	taskLogLimitBytes     = 256 * 1024
)

type lockedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newLockedBuffer(limit int) *lockedBuffer {
	return &lockedBuffer{limit: limit}
}

func (lb *lockedBuffer) Write(p []byte) (int, error) {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	if lb.limit > 0 && lb.buf.Len() >= lb.limit {
		lb.truncated = true
		return len(p), nil
	}
	remain := lb.limit - lb.buf.Len()
	if lb.limit > 0 && len(p) > remain {
		_, _ = lb.buf.Write(p[:remain])
		lb.truncated = true
		return len(p), nil
	}
	_, _ = lb.buf.Write(p)
	return len(p), nil
}

func (lb *lockedBuffer) String() (string, bool) {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	return lb.buf.String(), lb.truncated
}

type bgTask struct {
	mu        sync.RWMutex
	id        string
	name      string
	cwd       string
	command   string
	pid       int
	status    string // running, completed, failed, stopped, timed_out
	exitCode  int
	startedAt time.Time
	endedAt   time.Time
	stdout    *lockedBuffer
	stderr    *lockedBuffer
	cancel    context.CancelFunc
	done      chan struct{}
}

func (t *bgTask) summary() map[string]any {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var durMs int64
	if !t.endedAt.IsZero() {
		durMs = t.endedAt.Sub(t.startedAt).Milliseconds()
	} else {
		durMs = time.Since(t.startedAt).Milliseconds()
	}
	res := map[string]any{
		"task_id":     t.id,
		"status":      t.status,
		"pid":         t.pid,
		"cwd":         t.cwd,
		"command":     t.command,
		"exit_code":   t.exitCode,
		"started_at":  t.startedAt.UTC().Format(time.RFC3339),
		"duration_ms": durMs,
	}
	if t.name != "" {
		res["name"] = t.name
	}
	if !t.endedAt.IsZero() {
		res["ended_at"] = t.endedAt.UTC().Format(time.RFC3339)
	}
	return res
}

type TaskManager struct {
	mu    sync.Mutex
	seq   int
	tasks map[string]*bgTask
	order []string
}

func NewTaskManager() *TaskManager {
	return &TaskManager{
		tasks: make(map[string]*bgTask),
	}
}

func (tm *TaskManager) Start(cwd, command, name string, timeoutSec int, env []string) (*bgTask, error) {
	if timeoutSec <= 0 {
		timeoutSec = defaultTaskTimeoutSec
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	cmd := newShellCommand(command)
	cmd.Dir = cwd
	cmd.Env = env

	outBuf := newLockedBuffer(taskLogLimitBytes)
	errBuf := newLockedBuffer(taskLogLimitBytes)
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf

	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}

	tm.mu.Lock()
	tm.seq++
	id := fmt.Sprintf("task-%d", tm.seq)
	task := &bgTask{
		id:        id,
		name:      name,
		cwd:       cwd,
		command:   command,
		pid:       cmd.Process.Pid,
		status:    "running",
		exitCode:  -1,
		startedAt: time.Now(),
		stdout:    outBuf,
		stderr:    errBuf,
		cancel:    cancel,
		done:      make(chan struct{}),
	}
	tm.tasks[id] = task
	tm.order = append(tm.order, id)
	tm.pruneLocked()
	tm.mu.Unlock()

	go func() {
		defer close(task.done)
		defer cancel()

		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()

		var waitErr error
		var killedByCtx bool
		select {
		case waitErr = <-waitCh:
		case <-ctx.Done():
			killedByCtx = true
			if cmd.Process != nil {
				killProcessTree(cmd.Process.Pid)
			}
			waitErr = <-waitCh
		}

		exitCode := 0
		if waitErr != nil {
			if ee, ok := waitErr.(*exec.ExitError); ok {
				exitCode = ee.ExitCode()
			} else {
				exitCode = -1
			}
		}

		task.mu.Lock()
		task.endedAt = time.Now()
		task.exitCode = exitCode
		if task.status == "running" {
			switch {
			case killedByCtx && ctx.Err() == context.DeadlineExceeded:
				task.status = "timed_out"
			case killedByCtx:
				task.status = "stopped"
			case exitCode == 0:
				task.status = "completed"
			default:
				task.status = "failed"
			}
		}
		task.mu.Unlock()
	}()

	return task, nil
}

func (tm *TaskManager) Stop(id string) (map[string]any, error) {
	tm.mu.Lock()
	task, ok := tm.tasks[id]
	tm.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("task %q not found", id)
	}

	task.mu.Lock()
	wasRunning := task.status == "running"
	pid := task.pid
	if wasRunning {
		task.status = "stopped"
	}
	task.mu.Unlock()

	if wasRunning {
		killProcessTree(pid)
		task.cancel()
		select {
		case <-task.done:
		case <-time.After(3 * time.Second):
		}
	}
	return task.summary(), nil
}

func (tm *TaskManager) Status(id string) (map[string]any, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if id != "" {
		task, ok := tm.tasks[id]
		if !ok {
			return nil, fmt.Errorf("task %q not found", id)
		}
		return task.summary(), nil
	}
	list := make([]map[string]any, 0, len(tm.tasks))
	for _, tid := range tm.order {
		if t, ok := tm.tasks[tid]; ok {
			list = append(list, t.summary())
		}
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i]["task_id"].(string) < list[j]["task_id"].(string)
	})
	return map[string]any{
		"count": len(list),
		"tasks": list,
	}, nil
}

func (tm *TaskManager) Logs(id string, tailLines int) (map[string]any, error) {
	tm.mu.Lock()
	task, ok := tm.tasks[id]
	tm.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("task %q not found", id)
	}
	if tailLines <= 0 {
		tailLines = 100
	}
	stdoutStr, stdoutTrunc := task.stdout.String()
	stderrStr, stderrTrunc := task.stderr.String()
	res := task.summary()
	res["stdout"] = tailString(stdoutStr, tailLines)
	res["stderr"] = tailString(stderrStr, tailLines)
	res["stdout_truncated"] = stdoutTrunc
	res["stderr_truncated"] = stderrTrunc
	return res, nil
}

func (tm *TaskManager) ActiveCount() int {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	count := 0
	for _, t := range tm.tasks {
		t.mu.RLock()
		if t.status == "running" {
			count++
		}
		t.mu.RUnlock()
	}
	return count
}

func (tm *TaskManager) StopAll() {
	tm.mu.Lock()
	ids := make([]string, 0, len(tm.tasks))
	for id := range tm.tasks {
		ids = append(ids, id)
	}
	tm.mu.Unlock()
	for _, id := range ids {
		_, _ = tm.Stop(id)
	}
}

func (tm *TaskManager) pruneLocked() {
	if len(tm.order) <= maxRetainedTasks {
		return
	}
	kept := make([]string, 0, len(tm.order))
	for _, id := range tm.order {
		t, ok := tm.tasks[id]
		if !ok {
			continue
		}
		t.mu.RLock()
		running := t.status == "running"
		t.mu.RUnlock()
		if !running && len(tm.tasks) > maxRetainedTasks {
			delete(tm.tasks, id)
			continue
		}
		kept = append(kept, id)
	}
	tm.order = kept
}

func tailString(s string, maxLines int) string {
	if s == "" || maxLines <= 0 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) <= maxLines {
		return s
	}
	return strings.Join(lines[len(lines)-maxLines:], "\n") + "\n"
}
