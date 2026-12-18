// Package web serves the desktop agent's read-only panel: an embedded
// single-page UI plus JSON endpoints over the state database. It never writes
// to the database and binds only to the loopback interface.
package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// RuntimeInfo is the content of the agent runtime file. It lets `ftpup panel`
// and the tray locate a running agent without guessing the ephemeral port.
type RuntimeInfo struct {
	Port    int    `json:"port"`
	Token   string `json:"token"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

// WriteRuntime records the running agent's address at the platform runtime
// path, replacing any previous file.
func WriteRuntime(info RuntimeInfo) error {
	path, err := RuntimePath()
	if err != nil {
		return err
	}
	return writeRuntimeFile(path, info)
}

// LoadRuntime reads the runtime file. A missing file is reported as an error;
// callers should treat that as "no agent running".
func LoadRuntime() (*RuntimeInfo, error) {
	path, err := RuntimePath()
	if err != nil {
		return nil, err
	}
	return loadRuntimeFile(path)
}

// RemoveRuntime deletes the runtime file. A missing file is not an error.
func RemoveRuntime() error {
	path, err := RuntimePath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove agent runtime file: %w", err)
	}
	return nil
}

// LiveRuntime returns the runtime info of a running agent, or nil when no live
// agent is publishing an address. A stale file (dead pid) or a file without a
// token is treated as absent.
func LiveRuntime() *RuntimeInfo {
	info, err := LoadRuntime()
	if err != nil || info.Token == "" || !ProcessAlive(info.PID) {
		return nil
	}
	return info
}

// PanelURL builds the one-time panel URL carrying the per-session token.
func PanelURL(port int, token string) string {
	return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token)
}

func writeRuntimeFile(path string, info RuntimeInfo) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create agent runtime directory: %w", err)
		}
	}
	data, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("encode agent runtime file: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write agent runtime file: %w", err)
	}
	return nil
}

func loadRuntimeFile(path string) (*RuntimeInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var info RuntimeInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("parse agent runtime file: %w", err)
	}
	return &info, nil
}
