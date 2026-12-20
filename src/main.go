package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	sub := os.Args[1]
	fs := flag.NewFlagSet(sub, flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfigPath(), "path to config.json")
	tokenPath := fs.String("token", defaultTokenPath(), "path to auth token file")
	auditPath := fs.String("audit", defaultAuditLogPath(), "path to audit.jsonl")
	addrFlag := fs.String("addr", "", "override daemon listen address (bridge/status/readonly)")
	_ = fs.Parse(os.Args[2:])

	var err error
	switch sub {
	case "init":
		err = cmdInit(*cfgPath, *tokenPath)
	case "daemon":
		err = runDaemon(*cfgPath, *tokenPath, *auditPath)
	case "bridge":
		addr := *addrFlag
		if addr == "" {
			if cfg, lErr := LoadConfig(*cfgPath); lErr == nil {
				addr = cfg.ListenAddr
			}
		}
		err = runBridge(addr, *tokenPath)
	case "stdio":
		err = runStdio(*cfgPath, *auditPath)
	case "status":
		err = cmdStatus(*cfgPath, *tokenPath, *addrFlag)
	case "readonly":
		args := fs.Args()
		if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
			fmt.Fprintln(os.Stderr, "Usage: gemini-go readonly <on|off>")
			os.Exit(1)
		}
		err = cmdReadOnly(*cfgPath, *tokenPath, *addrFlag, args[0] == "on")
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n\n", sub)
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "gemini-go %s failed: %v\n", sub, err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`gemini-go — Ultra-lightweight 2-tool local MCP daemon & bridge for Gemini Desktop

Usage:
  gemini-go init              Initialize config.json and auth token
  gemini-go daemon            Start loopback HTTP daemon (runs outside Gemini App Sandbox)
  gemini-go bridge            Start stdio->HTTP bridge (use this in Gemini Desktop Local MCP)
  gemini-go stdio             Run directly over stdio (for Gemini CLI / Antigravity)
  gemini-go status            Check running daemon status
  gemini-go readonly <on|off> Live toggle write kill-switch on running daemon
`)
}

func cmdInit(cfgPath, tokenPath string) error {
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		cfg := DefaultConfig()
		if err := SaveConfig(cfgPath, cfg); err != nil {
			return err
		}
		fmt.Printf("Created config: %s\n", cfgPath)
	} else {
		fmt.Printf("Config exists:  %s\n", cfgPath)
	}
	if _, err := EnsureToken(tokenPath); err != nil {
		return err
	}
	fmt.Printf("Token ready:    %s\n", tokenPath)
	return nil
}

func resolveAddr(cfgPath, override string) string {
	if override != "" {
		return override
	}
	if cfg, err := LoadConfig(cfgPath); err == nil && cfg.ListenAddr != "" {
		return cfg.ListenAddr
	}
	return DefaultListenAddr
}

func cmdStatus(cfgPath, tokenPath, addrFlag string) error {
	addr := resolveAddr(cfgPath, addrFlag)
	token, err := ReadToken(tokenPath)
	if err != nil {
		return err
	}
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/health", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("daemon not reachable at %s: %w", addr, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	fmt.Println(strings.TrimSpace(string(body)))
	return nil
}

func cmdReadOnly(cfgPath, tokenPath, addrFlag string, enabled bool) error {
	addr := resolveAddr(cfgPath, addrFlag)
	token, err := ReadToken(tokenPath)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]bool{"enabled": enabled})
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/admin/readonly", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	fmt.Println(strings.TrimSpace(string(body)))
	return nil
}
