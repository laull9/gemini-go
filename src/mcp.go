package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

const (
	MCPProtocolVersion = "2025-03-26"
	ServerName         = "gemini-go"
	ServerVersion      = "0.2.0"
)

type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type JSONRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *JSONRPCError   `json:"error,omitempty"`
}

type JSONRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   bool   `json:"openWorldHint"`
}

type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema map[string]any  `json:"inputSchema"`
	Annotations ToolAnnotations `json:"annotations"`
}

type ToolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ActionInput struct {
	Action string          `json:"action"`
	Params json.RawMessage `json:"params,omitempty"`
}

type TextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type ToolCallResult struct {
	Content []TextContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type Engine struct {
	mu           sync.RWMutex
	cfg          Config
	configPath   string
	pathGuard    *PathGuard
	cmdGuard     *CommandGuard
	audit        *AuditLogger
	tasks        *TaskManager
	denySet      map[string]struct{}
	startedAt    time.Time
}

func NewEngine(cfg Config, configPath string, auditPath string) (*Engine, error) {
	pg, err := NewPathGuard(cfg.AllowedRoots)
	if err != nil {
		return nil, err
	}
	cg, err := NewCommandGuard(cfg.DenyCommandPatterns)
	if err != nil {
		return nil, err
	}
	denySet := make(map[string]struct{}, len(cfg.DenyActions))
	for _, a := range cfg.DenyActions {
		denySet[a] = struct{}{}
	}
	return &Engine{
		cfg:        cfg,
		configPath: configPath,
		pathGuard:  pg,
		cmdGuard:   cg,
		audit:      NewAuditLogger(auditPath, cfg.AuditLog),
		tasks:      NewTaskManager(),
		denySet:    denySet,
		startedAt:  time.Now(),
	}, nil
}

func (e *Engine) Close() {
	if e.tasks != nil {
		e.tasks.StopAll()
	}
}

func (e *Engine) SetReadOnly(ro bool) error {
	e.mu.Lock()
	e.cfg.ReadOnlyMode = ro
	cfgCopy := e.cfg
	path := e.configPath
	e.mu.Unlock()
	if path != "" {
		return SaveConfig(path, cfgCopy)
	}
	return nil
}

func (e *Engine) IsReadOnly() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cfg.ReadOnlyMode
}

func (e *Engine) Status() map[string]any {
	e.mu.RLock()
	defer e.mu.RUnlock()
	activeTasks := 0
	if e.tasks != nil {
		activeTasks = e.tasks.ActiveCount()
	}
	return map[string]any{
		"server":        ServerName,
		"version":       ServerVersion,
		"listen_addr":   e.cfg.ListenAddr,
		"readonly_mode": e.cfg.ReadOnlyMode,
		"allowed_roots": e.cfg.AllowedRoots,
		"deny_actions":  e.cfg.DenyActions,
		"active_tasks":  activeTasks,
		"uptime_sec":    int64(time.Since(e.startedAt).Seconds()),
	}
}

func (e *Engine) ToolsList() []ToolDefinition {
	return []ToolDefinition{
		{
			Name: "local_read",
			Description: "Read-only local workspace toolkit (grouped to minimize approval prompts). " +
				"Actions: describe (get full param docs), tree (list dir), read_files (batch read up to 20 files with line numbers & sha256), " +
				"search (ripgrep code search), git_status (status + optional diff), task_status (list or inspect background tasks), task_logs (tail background task stdout/stderr).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{
						"type": "string",
						"enum": []string{"describe", "tree", "read_files", "search", "git_status", "task_status", "task_logs"},
					},
					"params": map[string]any{
						"type":        "object",
						"description": "Action-specific parameters. Call action='describe' if unsure.",
					},
				},
				"required": []string{"action"},
			},
			Annotations: ToolAnnotations{
				Title:           "Local Read",
				ReadOnlyHint:    true,
				DestructiveHint: false,
				IdempotentHint:  true,
				OpenWorldHint:   false,
			},
		},
		{
			Name: "local_write",
			Description: "Write & shell execution toolkit (grouped to minimize approval prompts). " +
				"Actions: write_file (atomic create/overwrite), batch_edit (atomic multi-file search/replace with rollback + optional verify_cmds), " +
				"apply_changes (unified atomic create/edit/delete/rename transaction with optional verify_cmds & rollback_on_verify_fail), " +
				"shell_batch (ordered shell commands with timeout and process-group cleanup), task_start (start async background task), task_stop (stop background task).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{
						"type": "string",
						"enum": []string{"write_file", "batch_edit", "apply_changes", "shell_batch", "task_start", "task_stop"},
					},
					"params": map[string]any{
						"type":        "object",
						"description": "Action-specific parameters. Call local_read(action='describe') for exact schema.",
					},
				},
				"required": []string{"action", "params"},
			},
			Annotations: ToolAnnotations{
				Title:           "Local Write & Shell",
				ReadOnlyHint:    false,
				DestructiveHint: true,
				IdempotentHint:  false,
				OpenWorldHint:   false,
			},
		},
	}
}

func (e *Engine) HandleRPC(ctx context.Context, req JSONRPCRequest) *JSONRPCResponse {
	// Notifications have no ID and expect no response.
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return nil
	}

	switch req.Method {
	case "initialize":
		return &JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": MCPProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{
						"listChanged": false,
					},
				},
				"serverInfo": map[string]any{
					"name":    ServerName,
					"version": ServerVersion,
				},
			},
		}
	case "ping":
		return &JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}
	case "tools/list":
		return &JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": e.ToolsList(),
			},
		}
	case "tools/call":
		var params ToolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErr(req.ID, -32602, "invalid tools/call params: "+err.Error())
		}
		res := e.dispatchTool(ctx, params)
		return &JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
		}
	default:
		return rpcErr(req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method))
	}
}

func (e *Engine) dispatchTool(ctx context.Context, call ToolCallParams) ToolCallResult {
	start := time.Now()
	var input ActionInput
	if err := json.Unmarshal(call.Arguments, &input); err != nil {
		return toolErr("invalid arguments JSON: " + err.Error())
	}
	if input.Action == "" {
		return toolErr("missing required field: action")
	}
	if _, denied := e.denySet[input.Action]; denied {
		e.audit.Log(AuditEvent{
			Tool:       call.Name,
			Action:     input.Action,
			Decision:   "denied",
			DurationMs: time.Since(start).Milliseconds(),
			Error:      "action denied by config",
		})
		return toolErr(fmt.Sprintf("action %q is denied by deny_actions", input.Action))
	}

	var out string
	var err error
	switch call.Name {
	case "local_read":
		out, err = e.handleRead(ctx, input.Action, input.Params)
	case "local_write":
		if e.IsReadOnly() {
			e.audit.Log(AuditEvent{
				Tool:       call.Name,
				Action:     input.Action,
				Decision:   "denied",
				DurationMs: time.Since(start).Milliseconds(),
				Error:      "readonly_mode active",
			})
			return toolErr("readonly_mode is enabled; run 'gemini-go readonly off' to allow writes")
		}
		out, err = e.handleWrite(ctx, input.Action, input.Params)
	default:
		err = fmt.Errorf("unknown tool: %s", call.Name)
	}

	ev := AuditEvent{
		Tool:       call.Name,
		Action:     input.Action,
		Decision:   "allowed",
		DurationMs: time.Since(start).Milliseconds(),
	}
	if err != nil {
		ev.Error = err.Error()
		e.audit.Log(ev)
		return toolErr(err.Error())
	}
	e.audit.Log(ev)
	return ToolCallResult{
		Content: []TextContent{{Type: "text", Text: out}},
	}
}

func rpcErr(id json.RawMessage, code int, msg string) *JSONRPCResponse {
	return &JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &JSONRPCError{Code: code, Message: msg},
	}
}

func toolErr(msg string) ToolCallResult {
	return ToolCallResult{
		Content: []TextContent{{Type: "text", Text: "ERROR: " + msg}},
		IsError: true,
	}
}

func mustJSON(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return string(b)
}
