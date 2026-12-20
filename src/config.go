package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	DefaultListenAddr = "127.0.0.1:18766"
	DefaultTimeoutSec = 60
	MaxOutputBytes    = 256 * 1024
)

type Config struct {
	ListenAddr          string            `json:"listen_addr"`
	AllowedRoots        []string          `json:"allowed_roots"`
	DenyActions         []string          `json:"deny_actions"`
	DenyCommandPatterns []string          `json:"deny_command_patterns"`
	ExtraPaths          []string          `json:"extra_paths,omitempty"`
	ExtraEnv            map[string]string `json:"extra_env,omitempty"`
	ReadOnlyMode        bool              `json:"readonly_mode"`
	AuditLog            bool              `json:"audit_log"`
	DefaultTimeoutSec   int               `json:"default_timeout_sec"`
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return os.Getenv("HOME")
	}
	return h
}

func defaultConfigPath() string {
	if p := os.Getenv("GEMINI_GO_CONFIG"); p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		if dir, err := os.UserConfigDir(); err == nil && dir != "" {
			return filepath.Join(dir, "gemini-go", "config.json")
		}
	}
	return filepath.Join(homeDir(), ".config", "gemini-go", "config.json")
}

func defaultDataDir() string {
	if p := os.Getenv("GEMINI_GO_DATA_DIR"); p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
			return filepath.Join(dir, "gemini-go")
		}
	}
	return filepath.Join(homeDir(), ".local", "share", "gemini-go")
}

func defaultTokenPath() string {
	return filepath.Join(defaultDataDir(), "token")
}

func defaultAuditLogPath() string {
	return filepath.Join(defaultDataDir(), "audit.jsonl")
}

func DefaultConfig() Config {
	projectsDir := filepath.Join(homeDir(), "Projects")
	return Config{
		ListenAddr:   DefaultListenAddr,
		AllowedRoots: []string{projectsDir},
		DenyActions:  []string{},
		DenyCommandPatterns: []string{
			`(?i)\brm\s+-[a-z]*r[a-z]*f[a-z]*\s+(/|~|\$HOME)\b`,
			`(?i)\brm\s+-[a-z]*f[a-z]*r[a-z]*\s+(/|~|\$HOME)\b`,
			`(?i)\brm\s+-[a-z]*r[a-z]*f[a-z]*\s+.*\.git\b`,
			`(?i)\bgit\s+push\s+.*(--force|-f)\b`,
			`(?i)\bgit\s+reset\s+--hard\b`,
			`(?i)\bsudo\b`,
			`(?i)\bmkfs\b`,
			`(?i)\bdd\s+if=`,
			`(?i)\bshutdown\b`,
			`(?i)\breboot\b`,
			`(?i)\bformat\s+[a-z]:`,
			`(?i)\brd\s+/s\s+/q\s+[a-z]:\\$`,
		},
		ExtraPaths:        []string{},
		ExtraEnv:          map[string]string{},
		ReadOnlyMode:      false,
		AuditLog:          true,
		DefaultTimeoutSec: DefaultTimeoutSec,
	}
}

func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = DefaultListenAddr
	}
	if cfg.DefaultTimeoutSec <= 0 {
		cfg.DefaultTimeoutSec = DefaultTimeoutSec
	}
	return cfg, nil
}

func SaveConfig(path string, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func EnsureToken(path string) (string, error) {
	if data, err := os.ReadFile(path); err == nil {
		tok := strings.TrimSpace(string(data))
		if len(tok) >= 32 {
			return tok, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	return tok, nil
}

func ReadToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(data))
	if tok == "" {
		return "", errors.New("empty auth token")
	}
	return tok, nil
}
