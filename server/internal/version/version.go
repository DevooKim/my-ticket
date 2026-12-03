// Package version is the one version number every build of my-ticket carries (SPEC §19).
package version

import "strings"

// value is set at link time (-ldflags "-X my-ticket/server/internal/version.value=0.1.0+abc1234"),
// which only works on a package variable. Everything else receives a Info by parameter.
var value = "dev"

// Info is a version split from its optional commit: "0.1.0+abc1234" is Version 0.1.0 at Commit abc1234.
type Info struct {
	Version string
	Commit  string
}

// Current is the version this binary was built as.
func Current() Info { return Parse(value) }

// Parse splits a display string at the first "+".
func Parse(s string) Info {
	version, commit, _ := strings.Cut(strings.TrimSpace(s), "+")
	return Info{Version: version, Commit: commit}
}

// String is the display form: the version, then +commit when the build is not a release commit.
func (i Info) String() string {
	if i.Commit == "" {
		return i.Version
	}
	return i.Version + "+" + i.Commit
}
