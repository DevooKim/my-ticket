package main

import (
	"crypto/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"my-ticket/server/internal/runner"
)

func TestRunnerDirectoryPicker(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.home = t.TempDir()
	group := filepath.Join(f.home, "Projects")
	repo := filepath.Join(group, "Example & tools")
	for _, path := range []string{group, filepath.Join(f.home, ".hidden")} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(gitRepo(t), repo); err != nil {
		t.Fatal(err)
	}
	homeRepo := filepath.Join(f.home, "Top repo")
	if err := os.Rename(gitRepo(t), homeRepo); err != nil {
		t.Fatal(err)
	}
	protected := filepath.Join(f.home, "Desktop")
	if runtime.GOOS == "darwin" {
		if err := os.Mkdir(protected, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sub := filepath.Join(repo, "src")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	link := filepath.Join(f.home, "outside")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	endpoint := "/api/runners/" + f.runnerID + "/directories"
	f.call(http.MethodGet, endpoint, f.human, nil, nil, http.StatusServiceUnavailable)
	f.startRunner([]string{"claude"}, nil)
	list := func(path string) runner.DirectoryListing {
		var out runner.DirectoryListing
		f.call(http.MethodGet, endpoint+"?path="+url.QueryEscape(path), f.human, nil, &out)
		return out
	}
	for _, tc := range []struct {
		name, request, path, parent string
		git                         bool
		folders                     []runner.Directory
	}{
		{"home", "", f.home, "", false, []runner.Directory{{Name: "Projects"}, {Name: "Top repo"}}},
		{"home repository", homeRepo, homeRepo, f.home, true, nil},
		{"container", group, group, f.home, false, []runner.Directory{{Name: "Example & tools", Git: true}}},
		{"repository", repo, repo, group, true, []runner.Directory{{Name: "src"}}},
		{"subfolder", sub, sub, repo, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := list(tc.request)
			if out.Path != tc.path || out.Parent != tc.parent || out.Git != tc.git || out.Truncated || !slices.Equal(out.Folders, tc.folders) {
				t.Fatalf("folder listing: %+v", out)
			}
		})
	}
	for _, tc := range []struct{ name, path string }{
		{"absolute outside home", outside},
		{"parent traversal", f.home + "/../" + filepath.Base(f.home)},
		{"symlink outside home", link},
		{"hidden folder", filepath.Join(f.home, ".hidden")},
		{"regular file", filepath.Join(repo, "README.md")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.call(http.MethodGet, endpoint+"?path="+url.QueryEscape(tc.path), f.human, nil, nil, http.StatusBadRequest)
		})
	}

	if runtime.GOOS == "darwin" {
		var out struct{ Detail string }
		f.call(http.MethodGet, endpoint+"?path="+url.QueryEscape(protected), f.human, nil, &out, http.StatusLocked)
		if out.Detail != runner.DirectoryPermissionRequired {
			t.Fatalf("expected a folder permission error, got %+v", out)
		}
	}

	botToken := rand.Text()
	if _, err := f.conn.ExecContext(t.Context(), `INSERT INTO api_tokens (id, hash, actor_id) VALUES (?, ?, ?)`, newID(t), f.auth.Hash(botToken), seedBot); err != nil {
		t.Fatal(err)
	}
	// No credential is the owner, who owns this runner.
	f.call(http.MethodGet, endpoint, "", nil, nil, http.StatusOK)
	f.call(http.MethodGet, endpoint, f.token, nil, nil, http.StatusUnauthorized)
	f.call(http.MethodGet, endpoint, botToken, nil, nil, http.StatusForbidden)

	f.setRepo(list(repo).Path)
	run := f.waitState(f.assign(seedBot), "running")
	file, err := f.state.Load(run.ID)
	if err != nil || file.Repo != repo || file.Worktree != f.terminal(run.Terminal.String).Job.Worktree {
		t.Fatalf("run did not use selected repository: %+v, %v", file, err)
	}
	f.call(http.MethodGet, endpoint, file.Token, nil, nil, http.StatusForbidden)
}
