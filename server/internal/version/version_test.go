package version

import (
	"strings"
	"testing"
)

func TestParseAndString(t *testing.T) {
	for _, tc := range []struct {
		in      string
		version string
		commit  string
	}{
		{"1.2.3", "1.2.3", ""},
		{"1.2.3+abc1234", "1.2.3", "abc1234"},
		{" 4.5.6+deadbee\n", "4.5.6", "deadbee"},
		{"dev", "dev", ""},
		{"", "", ""},
	} {
		got := Parse(tc.in)
		if got.Version != tc.version || got.Commit != tc.commit {
			t.Errorf("Parse(%q) = %+v, want version %q commit %q", tc.in, got, tc.version, tc.commit)
		}
		if want := strings.TrimSpace(tc.in); got.String() != want {
			t.Errorf("Parse(%q).String() = %q, want %q", tc.in, got.String(), want)
		}
	}
}

func TestCurrentUsesLinkedValue(t *testing.T) {
	if got := Current(); got.Version == "" {
		t.Errorf("Current() = %+v, want a version even without -ldflags", got)
	}
}
