package tern

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSeparateTern(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	a.Home, a.Settings = filepath.Join(t.TempDir(), "tern"), t.TempDir()
	if err := os.WriteFile(filepath.Join(a.Settings, "settings.json"), []byte(`{"font_size":15}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := a.environ([]string{"TERN_DAEMON_SOCKET=/person", "HOME=/h"}, 0)
	if last := len(env) - 1; env[last] != "TERN_DAEMON_SOCKET="+a.Home+"/daemon.sock" || !slices.Contains(env, "TERN_CONFIG_DIR="+a.Home) {
		t.Fatalf("env %q", env)
	}
	f.set("down", "")
	terminal, pane := start(t, a, testJob(t))
	if !strings.HasPrefix(terminal, "mt:") {
		t.Fatalf("address %q could be a pane of the person's Tern", terminal)
	}
	if data, err := os.ReadFile(filepath.Join(a.Home, "settings.json")); err != nil || !strings.Contains(string(data), "15") {
		t.Fatalf("the window would not look like the person's: %s %v", data, err)
	}
	f.set("screen.0", "hello")
	if screen, err := a.Screen(t.Context(), terminal); err != nil || !strings.Contains(screen, "hello") {
		t.Fatalf("screen %q %v", screen, err)
	}
	if err := a.Deliver(t.Context(), terminal, "more"); err != nil {
		t.Fatal(err)
	}
	if err := a.Open(t.Context(), pane); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(f.calls(), "\n")
	for _, want := range []string{"send " + id(pane) + " paste -- more", "focus " + id(pane) + " --window ", "reopen "} {
		if !strings.Contains(calls, want) {
			t.Fatalf("no %q in\n%s", want, calls)
		}
	}
	if err := a.Open(t.Context(), 999); !errors.Is(err, errGone) {
		t.Fatalf("opened a terminal that is not there: %v", err)
	}
}

// Both Terns count panes from the start, so an address must not cross over.
func TestAddressStaysInItsTern(t *testing.T) {
	t.Parallel()
	shared, separate := &Adapter{}, &Adapter{Home: "/x"}
	for _, a := range []*Adapter{shared, separate} {
		if pane, ok := a.address(a.terminal(7)); !ok || pane != 7 {
			t.Fatalf("own address %q: %d %v", a.terminal(7), pane, ok)
		}
	}
	if _, ok := shared.address(separate.terminal(7)); ok {
		t.Fatal("the person's Tern took an address of the other")
	}
	if _, ok := separate.address(shared.terminal(7)); ok {
		t.Fatal("the separate Tern took an address of the person's")
	}
	if CheckHome("/"+strings.Repeat("a", 100)) == nil || CheckHome("/short") != nil {
		t.Fatal("socket path length")
	}
}
