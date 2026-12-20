package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// runBridge forwards newline-delimited JSON-RPC over stdin/stdout to the local loopback daemon.
// It only needs access to ~/.local/share/gemini-go/token and 127.0.0.1, so it works cleanly
// inside Gemini for macOS's default Local MCP App Sandbox.
func runBridge(listenAddr, tokenPath string) error {
	if listenAddr == "" {
		listenAddr = DefaultListenAddr
	}
	token, err := ReadToken(tokenPath)
	if err != nil {
		return fmt.Errorf("cannot read token %s (did you run 'gemini-go init' and start the daemon?): %w", tokenPath, err)
	}
	endpoint := "http://" + listenAddr + "/mcp"
	client := &http.Client{Timeout: 5 * time.Minute}

	reader := bufio.NewReaderSize(os.Stdin, 256*1024)
	writer := bufio.NewWriter(os.Stdout)

	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			trimmed := bytes.TrimSpace(line)
			out, forwardErr := forwardRPC(client, endpoint, token, trimmed)
			if forwardErr != nil {
				// Return a valid JSON-RPC error if the request had an ID.
				var req JSONRPCRequest
				if json.Unmarshal(trimmed, &req) == nil && len(req.ID) > 0 && string(req.ID) != "null" {
					errResp := rpcErr(req.ID, -32000, "bridge error: "+forwardErr.Error())
					if b, mErr := json.Marshal(errResp); mErr == nil {
						_, _ = writer.Write(b)
						_ = writer.WriteByte('\n')
						_ = writer.Flush()
					}
				}
			} else if len(out) > 0 {
				_, _ = writer.Write(out)
				_ = writer.WriteByte('\n')
				_ = writer.Flush()
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func forwardRPC(client *http.Client, endpoint, token string, payload []byte) ([]byte, error) {
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("daemon unreachable at %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("daemon HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return bytes.TrimSpace(body), nil
}

// runStdio runs the MCP engine directly over stdio (useful for Gemini CLI / Antigravity / testing).
func runStdio(cfgPath, auditPath string) error {
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		return err
	}
	engine, err := NewEngine(cfg, cfgPath, auditPath)
	if err != nil {
		return err
	}

	reader := bufio.NewReaderSize(os.Stdin, 256*1024)
	writer := bufio.NewWriter(os.Stdout)
	ctx := context.Background()

	for {
		line, err := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var req JSONRPCRequest
			if uErr := json.Unmarshal(trimmed, &req); uErr != nil {
				b, _ := json.Marshal(rpcErr(nil, -32700, "parse error: "+uErr.Error()))
				_, _ = writer.Write(b)
				_ = writer.WriteByte('\n')
				_ = writer.Flush()
			} else if resp := engine.HandleRPC(ctx, req); resp != nil {
				b, _ := json.Marshal(resp)
				_, _ = writer.Write(b)
				_ = writer.WriteByte('\n')
				_ = writer.Flush()
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}
