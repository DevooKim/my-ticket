package main

import (
	"os"
	"path/filepath"
)

// Folder overrides that only mt reads. The launchd job passes these instead of
// XDG_*, which the execution tool also reads: forwarding them would point it at
// another daemon than the one in the user's session.
const (
	configDirEnv = "MT_CONFIG_DIR"
	stateDirEnv  = "MT_STATE_DIR"
)

// folder returns the absolute path in env, else the XDG-based default.
func folder(env string, fallback func() (string, error)) (string, error) {
	if dir := os.Getenv(env); filepath.IsAbs(dir) {
		return filepath.Clean(dir), nil
	}
	return fallback()
}
