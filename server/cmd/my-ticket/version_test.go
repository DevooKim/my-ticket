package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"my-ticket/server/internal/version"
)

// testBuild is a made-up build, so no test depends on the repository's VERSION file.
var testBuild = version.Parse("9.8.7+test123")

func TestHealthReportsTheBuild(t *testing.T) {
	router, _, _ := newRouter(nil, nil, nil, t.TempDir(), testBuild)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	var body struct{ Status, Version, Commit string }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Version != "9.8.7" || body.Commit != "test123" {
		t.Errorf("health = %+v, want version 9.8.7 and commit test123", body)
	}
}

func TestMCPServerReportsTheBuild(t *testing.T) {
	f := newMCPFixture(t)
	for _, path := range []string{"/mcp", "/mcp/readonly"} {
		session := f.connect(path, f.full)
		if got := session.InitializeResult().ServerInfo.Version; got != testBuild.String() {
			t.Errorf("%s server version = %q, want %q", path, got, testBuild.String())
		}
	}
}

var runnerBuild = version.Parse("4.5.6+runner1")

// The runner row used to carry a hard-coded 0.1.0 for every runner, which hid stale ones (SPEC §19).
func TestRunnerReportsItsOwnBuild(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.startRunner(nil, nil)
	var self struct{ Version string }
	f.call(http.MethodGet, "/api/runner", f.token, nil, &self)
	if self.Version != runnerBuild.String() {
		t.Errorf("server recorded runner version %q, want %q", self.Version, runnerBuild.String())
	}
}
