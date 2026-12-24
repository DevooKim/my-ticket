package runner

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-ticket/server/internal/trust"
)

func TestTrustBeforeARun(t *testing.T) {
	claude := filepath.Join(t.TempDir(), ".claude.json")
	if err := os.WriteFile(claude, []byte(`{"projects":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	agy := func(help string) []string { return []string{"/bin/sh", "-c", "echo '" + help + "'"} }
	r := &Runner{Log: slog.New(slog.DiscardHandler), Trust: trust.Files{Claude: claude}, Commands: map[string][]string{"agy": agy("--settings")}}
	s := &session{r: r, ctx: t.Context()}
	repo := gitRepo(t)
	if folder := s.trustRun(Job{ADE: "claude", Repo: repo}, "/w"); folder != "" {
		t.Fatalf("claude folder %q", folder)
	}
	if data, _ := os.ReadFile(claude); !strings.Contains(string(data), `"hasTrustDialogAccepted": true`) {
		t.Fatalf("repository not trusted: %s", data)
	}
	if folder := s.trustRun(Job{ADE: "agy", Repo: repo}, "/w"); folder != "/w" {
		t.Fatalf("agy folder %q", folder)
	}
	r.Commands["agy"] = agy("--model")
	if folder := s.trustRun(Job{ADE: "agy", Repo: repo}, "/w"); folder != "" {
		t.Fatalf("an agy without --settings would not start with %q", folder)
	}
}
