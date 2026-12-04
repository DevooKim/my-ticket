package ade

import (
	"slices"
	"testing"
)

func TestCheckEnvKey(t *testing.T) {
	for _, tc := range []struct {
		key string
		ok  bool
	}{
		{"CLAUDE_CONFIG_DIR", true}, {"CODEX_HOME", true}, {"GH_CONFIG_DIR", true}, {"_X1", true},
		{"lower", false}, {"1ST", false}, {"A-B", false}, {"", false}, {"A B", false},
		{"PATH", false}, {"HOME", false}, {"MT_STATE_DIR", false}, {"MT_WORKSPACE", false}, {"HC_SOCKET", false},
	} {
		if err := CheckEnvKey(tc.key); (err == nil) != tc.ok {
			t.Errorf("CheckEnvKey(%q) = %v, want ok %v", tc.key, err, tc.ok)
		}
	}
}

func TestEnvApplies(t *testing.T) {
	env := Env{"CLAUDE_CONFIG_DIR": "~/.claude-work", "CODEX_HOME": "~", "GH_CONFIG_DIR": "/abs/gh", "OLD": ""}.Expand("/home/u")
	want := Env{"CLAUDE_CONFIG_DIR": "/home/u/.claude-work", "CODEX_HOME": "/home/u", "GH_CONFIG_DIR": "/abs/gh", "OLD": ""}
	for key, value := range want {
		if env[key] != value {
			t.Fatalf("expanded %s = %q, want %q", key, env[key], value)
		}
	}
	if got := (Env{"A": "~user/x"}).Expand("/home/u")["A"]; got != "~user/x" {
		t.Fatalf("~user expanded: %q", got)
	}

	base := []string{"PATH=/bin", "OLD=inherited", "GH_CONFIG_DIR=/inherited/gh", "KEEP=1"}
	if got := env.Environ(base); !slices.Equal(got, []string{"PATH=/bin", "KEEP=1", "CLAUDE_CONFIG_DIR=/home/u/.claude-work", "CODEX_HOME=/home/u", "GH_CONFIG_DIR=/abs/gh"}) {
		t.Fatalf("environ: %q", got)
	}
	if got := Env(nil).Environ(base); !slices.Equal(got, base) {
		t.Fatalf("empty env changed the environment: %q", got)
	}

	argv := []string{"claude", "--model", "opus"}
	if got := env.Wrap(argv); !slices.Equal(got, []string{"env", "-u", "OLD", "CLAUDE_CONFIG_DIR=/home/u/.claude-work", "CODEX_HOME=/home/u", "GH_CONFIG_DIR=/abs/gh", "claude", "--model", "opus"}) {
		t.Fatalf("wrap: %q", got)
	}
	if got := Env(nil).Wrap(argv); !slices.Equal(got, argv) {
		t.Fatalf("empty env wrapped: %q", got)
	}

	t.Setenv("OLD", "inherited")
	t.Setenv("OTHER", "inherited")
	if env.Getenv("OLD") != "" || env.Getenv("OTHER") != "inherited" || env.Getenv("GH_CONFIG_DIR") != "/abs/gh" {
		t.Fatal("getenv does not answer like the started process")
	}

	got := env.Redact("read /home/u/.claude-work/x and /home/u/y and /abs/gh")
	if got != "read $CLAUDE_CONFIG_DIR/x and $CODEX_HOME/y and $GH_CONFIG_DIR" {
		t.Fatalf("redact: %q", got)
	}
}
