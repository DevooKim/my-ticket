package runner

import (
	"path/filepath"
	"testing"
)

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
		{"state", StateDirEnv, filepath.Join(home, "mt-state"), StateDir, filepath.Join(home, "mt-state")},
		{"config", ConfigDirEnv, filepath.Join(home, "mt-config"), ConfigDir, filepath.Join(home, "mt-config")},
		{"relative state is ignored", StateDirEnv, "relative", StateDir, filepath.Join(home, "xdg-state", "my-ticket")},
		{"relative config is ignored", ConfigDirEnv, "relative", ConfigDir, filepath.Join(home, "xdg-config", "my-ticket")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.env, tc.value)
			if got, err := tc.dir(); err != nil || got != tc.want {
				t.Fatalf("dir %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
