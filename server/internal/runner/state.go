package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// RunFile pairs a run with its worktree. `mt` inside a worktree finds its
// run, server and token here, so agents need no environment variables.
type RunFile struct {
	Run        string `json:"run"`
	Issue      string `json:"issue"`
	URL        string `json:"url"`
	Token      string `json:"token"`
	Repo       string `json:"repo"`
	Worktree   string `json:"worktree"`
	Branch     string `json:"branch"`
	BaseBranch string `json:"base_branch"`
	Terminal   string `json:"terminal,omitempty"`
	// Ended marks a run the server has ended whose file stays until the
	// server hears of it: a terminal that would not close, or a failed finish.
	// mt never takes its token.
	Ended bool `json:"ended,omitempty"`
	// Failed is the reason a finish failed. A finish sent again after the
	// report was lost repeats it instead of running steps that already ran.
	Failed string `json:"failed,omitempty"`
	// Succeeded marks a finish that went through, and Leftover the cleanup
	// that failed after its merge. Kept until the server confirms the report,
	// a finish sent again replays the success instead of merging, pushing
	// and deploying again.
	Succeeded bool   `json:"succeeded,omitempty"`
	Leftover  string `json:"leftover,omitempty"`
	// Deploy says this runner is merging the pull request and owes the
	// deploy, which a retry after a crash must still run.
	Deploy bool `json:"deploy,omitempty"`
}

// State is the runner state folder (SPEC §8.4): runs/<id>.json and worktrees/<key>.
type State struct{ Dir string }

func (s State) runsDir() string { return filepath.Join(s.Dir, "runs") }

// Worktree is where the worktree for an issue key lives.
func (s State) Worktree(issue string) string {
	return filepath.Join(s.Dir, "worktrees", strings.ToLower(issue))
}

func (s State) path(run string) (string, error) {
	if !runID.MatchString(run) {
		return "", errors.New("invalid run ID")
	}
	return filepath.Join(s.runsDir(), run+".json"), nil
}

// Save writes a run file with owner-only permissions.
func (s State) Save(file RunFile) error {
	path, err := s.path(file.Run)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.runsDir(), 0o700); err != nil {
		return fmt.Errorf("create runs folder: %w", err)
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("encode run file: %w", err)
	}
	return writePrivate(path, append(data, '\n'))
}

// writePrivate replaces a file atomically, created 0600 from the start.
func writePrivate(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("open %s: %w", filepath.Base(path), err)
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("protect %s: %w", filepath.Base(path), err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	return nil
}

func (s State) Load(run string) (RunFile, error) {
	var file RunFile
	path, err := s.path(run)
	if err != nil {
		return file, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return file, fmt.Errorf("read run file: %w", err)
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return file, fmt.Errorf("decode run file: %w", err)
	}
	return file, nil
}

// List returns every run file, skipping ones that cannot be read.
func (s State) List() ([]RunFile, error) {
	entries, err := os.ReadDir(s.runsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list run files: %w", err)
	}
	var files []RunFile
	for _, entry := range entries {
		run, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !runID.MatchString(run) {
			continue
		}
		file, err := s.Load(run)
		if err == nil && file.Run == run {
			files = append(files, file)
		}
	}
	return files, nil
}

func (s State) Remove(run string) error {
	path, err := s.path(run)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove run file: %w", err)
	}
	return nil
}

// FindByDir returns the run whose worktree contains dir.
func (s State) FindByDir(dir string) (RunFile, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return RunFile{}, fmt.Errorf("resolve folder: %w", err)
	}
	files, err := s.List()
	if err != nil {
		return RunFile{}, err
	}
	for _, file := range files {
		if file.Ended {
			continue
		}
		tree, err := filepath.EvalSymlinks(file.Worktree)
		if err == nil && (dir == tree || strings.HasPrefix(dir, tree+string(filepath.Separator))) {
			return file, nil
		}
	}
	return RunFile{}, errors.New("not inside a run worktree")
}
