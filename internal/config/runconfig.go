package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// RunConfig describes one GoLand-style Run/Debug configuration saved per workspace.
type RunConfig struct {
	Name       string `json:"name"`
	Mode       string `json:"mode"`                  // "debug" (go run / dlv debug) or "test"
	Package    string `json:"package"`               // e.g. "./cmd/gode" or "./..."
	Args       string `json:"args,omitempty"`        // CLI arguments passed to program
	Env        string `json:"env,omitempty"`         // semicolon or newline separated KEY=VALUE
	BuildFlags string `json:"build_flags,omitempty"` // e.g. "-tags=integration"
	WorkDir    string `json:"work_dir,omitempty"`    // optional override working dir
}

// RunConfigStore holds all Run/Debug configurations for one workspace root.
type RunConfigStore struct {
	Active  string      `json:"active,omitempty"`
	Configs []RunConfig `json:"configs,omitempty"`
}

func runConfigPath(rootDir string) string {
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		abs = rootDir
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	base := filepath.Dir(DefaultPath())
	return filepath.Join(base, "runconfigs", hex.EncodeToString(sum[:8])+".json")
}

// LoadRunConfigs loads saved run configurations for rootDir.
func LoadRunConfigs(rootDir string) RunConfigStore {
	data, err := os.ReadFile(runConfigPath(rootDir))
	if err != nil {
		return RunConfigStore{}
	}
	var st RunConfigStore
	if err := json.Unmarshal(data, &st); err != nil {
		return RunConfigStore{}
	}
	return st
}

// SaveRunConfigs atomically persists st for rootDir.
func SaveRunConfigs(rootDir string, st RunConfigStore) error {
	p := runConfigPath(rootDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// SplitArgs splits a shell-like argument string supporting single and double quotes.
func SplitArgs(raw string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	inTok := false
	for _, r := range raw {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			inTok = true
		case r == ' ' || r == '\t' || r == '\n':
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out
}

// ParseEnvMap parses "KEY=VAL;KEY2=VAL2" (or newline-separated) into a map.
func ParseEnvMap(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	out := make(map[string]string)
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == '\n' }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if k, v, ok := strings.Cut(part, "="); ok {
			k = strings.TrimSpace(k)
			if k != "" {
				out[k] = strings.TrimSpace(v)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
