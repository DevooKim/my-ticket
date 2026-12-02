package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-ticket/server/internal/runner"
)

// hc reads XDG_STATE_HOME to find its Herdr core, so the launchd job must not carry it.
func TestRunnerInstallKeepsXDGOutOfTheJob(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	c, _ := runnerCLI(t, server)
	if err := runner.SaveConfig(c.runnerPath, runner.Config{URL: server.URL, Token: "t", Tool: "fake", ADEs: []string{}}); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	t.Setenv("XDG_STATE_HOME", other)
	t.Setenv("XDG_CONFIG_HOME", other)
	if err := c.run(context.Background(), []string{"runner", "install"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(c.agentsDir, runner.LaunchdLabel+".plist"))
	if err != nil {
		t.Fatal(err)
	}
	plist := string(data)
	for _, banned := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", other} {
		if strings.Contains(plist, banned) {
			t.Fatalf("plist carries %s:\n%s", banned, plist)
		}
	}
	for _, want := range []string{
		"<key>MT_STATE_DIR</key>\n\t\t<string>" + c.stateDir + "</string>",
		"<key>MT_CONFIG_DIR</key>\n\t\t<string>" + filepath.Dir(c.runnerPath) + "</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist lacks %q:\n%s", want, plist)
		}
	}
}
