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

// The execution tool may read XDG_* to find its daemon, so the launchd job must not carry it.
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

func TestMTFoldersWinOverXDG(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "xdg-state"))
	for _, tc := range []struct {
		name, env, value string
		dir              func() (string, error)
		want             string
	}{
		{"state", stateDirEnv, filepath.Join(home, "mt-state"), runner.StateDir, filepath.Join(home, "mt-state")},
		{"config", configDirEnv, filepath.Join(home, "mt-config"), runner.ConfigDir, filepath.Join(home, "mt-config")},
		{"relative state is ignored", stateDirEnv, "relative", runner.StateDir, filepath.Join(home, "xdg-state", "my-ticket")},
		{"relative config is ignored", configDirEnv, "relative", runner.ConfigDir, filepath.Join(home, "xdg-config", "my-ticket")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, tc.value)
			if got, err := folder(tc.env, tc.dir); err != nil || got != tc.want {
				t.Fatalf("folder %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
