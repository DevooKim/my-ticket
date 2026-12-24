package tern

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
)

// maxSocket is the longest path macOS takes for a socket.
const maxSocket = 103

func socket(home string) string { return filepath.Join(home, "daemon.sock") }

// CheckHome reports a folder whose socket no daemon could open.
func CheckHome(home string) error {
	if path := socket(home); len(path) > maxSocket {
		return fmt.Errorf("the path of the runner's own Tern is too long for a socket (%d of %d bytes): %s", len(path), maxSocket, path)
	}
	return nil
}

// prepare makes Home. Its window looks like the person's own: it reads the
// same settings and themes. Plugins stay out, or each would run twice.
func (a *Adapter) prepare() error {
	if a.Home == "" {
		return nil
	}
	if err := os.MkdirAll(a.Home, 0o700); err != nil {
		return fmt.Errorf("create the folder of the runner's own Tern: %w", err)
	}
	from := a.settings()
	for _, name := range []string{"settings.json", "themes"} {
		if _, err := os.Stat(filepath.Join(from, name)); err != nil || from == "" {
			continue
		}
		if err := os.Symlink(filepath.Join(from, name), filepath.Join(a.Home, name)); err != nil && !errors.Is(err, os.ErrExist) {
			a.log().Warn("share Tern settings", "name", name, "error", err)
		}
	}
	return nil
}

// settings is the person's own Tern settings folder, or empty.
func (a *Adapter) settings() string {
	if a.Settings != "" {
		return a.Settings
	}
	if runtime.GOOS == "linux" {
		if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
			return filepath.Join(dir, "tern")
		}
	}
	home, err := os.UserHomeDir()
	switch {
	case err != nil:
		return ""
	case runtime.GOOS == "darwin":
		return filepath.Join(home, "Library", "Application Support", "Tern")
	}
	return filepath.Join(home, ".config", "tern")
}

// Open shows a pane of the Tern at Home in a window of its own, which holds
// only what runners started there.
func (a *Adapter) Open(ctx context.Context, pane int64) error {
	s, err := a.inspect(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(s.Panes, func(p paneInfo) bool { return p.Pane == pane }) {
		return fmt.Errorf("terminal %d: %w", pane, errGone)
	}
	if _, err := a.call(ctx, 0, "focus", id(pane), "--window", ""); err != nil {
		return err
	}
	_, err = a.call(ctx, 0, "reopen", "")
	return err
}
