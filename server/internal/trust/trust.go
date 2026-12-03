// Package trust registers a repository as trusted in the ADEs on the
// runner's machine, so their "trust this folder" dialog does not stop a bot's
// first run (SPEC §8.4). None of the ADEs offers a command for it, so the
// entry is added to the ADE's own settings file, the same way the ADE writes
// it when a person accepts the dialog. If an ADE changes that file's shape,
// registration fails and the dialog simply comes back.
package trust

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Outcomes of one ADE's registration.
const (
	Registered  = "registered"
	Trusted     = "trusted"
	Failed      = "failed"
	Unsupported = "unsupported"
)

// Failure reasons are shown to the user, so they follow the UI language.
const (
	ReasonNotRepo    = "저장소가 아님"
	ReasonNoFile     = "설정 파일 없음"
	ReasonUnreadable = "설정 파일을 읽지 못함"
	ReasonShape      = "설정 파일 형식이 다름"
	ReasonLocked     = "설정 파일이 잠겨 있음"
	ReasonBusy       = "설정 파일이 계속 바뀜"
	ReasonWrite      = "설정 파일 쓰기 실패"
	ReasonDistrusted = "신뢰 안 함으로 설정됨"
	ReasonPath       = "경로에 따옴표나 역슬래시가 있음"
)

// Result is one ADE's outcome.
type Result struct {
	ADE    string `json:"ade"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// Files names the settings file each ADE keeps its trust in. An empty name
// fails that ADE, so a zero Files never reaches a real home folder.
type Files struct {
	Claude string
	Codex  string
}

// DefaultFiles locates the files the ADEs started by this runner read:
// $CLAUDE_CONFIG_DIR/.claude.json or ~/.claude.json, and
// $CODEX_HOME/config.toml or ~/.codex/config.toml. getenv answers as the
// ADEs' environment would: the runner's [env] over its own.
func DefaultFiles(getenv func(string) string) (Files, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Files{}, fmt.Errorf("find home: %w", err)
	}
	files := Files{Claude: filepath.Join(home, ".claude.json"), Codex: filepath.Join(home, ".codex", "config.toml")}
	if dir := getenv("CLAUDE_CONFIG_DIR"); filepath.IsAbs(dir) {
		files.Claude = filepath.Join(dir, ".claude.json")
	}
	if dir := getenv("CODEX_HOME"); filepath.IsAbs(dir) {
		files.Codex = filepath.Join(dir, "config.toml")
	}
	return files, nil
}

// Register trusts the repository at path in each of ades that has a trust
// dialog. pi has none and is left out; agy is reported as unsupported because
// where and how it matches trusted folders could not be confirmed.
func Register(ctx context.Context, files Files, ades []string, path string) []Result {
	var results []Result
	root, rootErr := Root(ctx, path)
	for _, name := range ades {
		var result Result
		switch name {
		case "claude", "codex":
			switch {
			case rootErr != nil:
				result = Result{Result: Failed, Reason: ReasonNotRepo}
			case name == "claude":
				result = trustClaude(files.Claude, root, claudeLockWait)
			default:
				result = trustCodex(files.Codex, root)
			}
		case "agy":
			result = Result{Result: Unsupported}
		default:
			continue
		}
		result.ADE = name
		results = append(results, result)
	}
	return results
}

// Root is the main working tree of the repository at path, symlinks
// resolved. Both claude and codex look up a linked worktree's trust under
// that folder, and the runner's worktrees are linked worktrees.
func Root(ctx context.Context, path string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("find repository of %s: %w", path, err)
	}
	common := strings.TrimSpace(string(out))
	if filepath.Base(common) != ".git" {
		return "", fmt.Errorf("%s has no working tree", path)
	}
	root, err := filepath.EvalSymlinks(filepath.Dir(common))
	if err != nil {
		return "", fmt.Errorf("resolve repository root: %w", err)
	}
	return root, nil
}

func failed(reason string) Result { return Result{Result: Failed, Reason: reason} }

// errChanged means the file changed between reading and replacing it.
var errChanged = errors.New("settings file changed while it was edited")

// edit reads the file at path, asks change for its new contents and writes
// them back. A file that changes underneath is read again, a few times.
// change returns nil contents when nothing needs to change.
func edit(path string, change func([]byte) ([]byte, Result)) Result {
	// The ADE replaces the file by rename; edit the file behind a link, not the link.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	for range 3 {
		info, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return failed(ReasonNoFile)
		}
		if err != nil || !info.Mode().IsRegular() {
			return failed(ReasonUnreadable)
		}
		old, err := os.ReadFile(path)
		if err != nil {
			return failed(ReasonUnreadable)
		}
		next, result := change(old)
		if next == nil {
			return result
		}
		err = replace(path, old, next, info.Mode().Perm())
		if errors.Is(err, errChanged) {
			continue
		}
		if err != nil {
			return failed(ReasonWrite)
		}
		return result
	}
	return failed(ReasonBusy)
}

// BackupSuffix names the one backup kept beside a settings file before it is
// changed. The ADEs keep backups of their own under other names.
const BackupSuffix = ".my-ticket-backup"

// replace keeps a backup of old, then swaps next in by renaming a temporary
// file over path, unless path no longer holds old.
func replace(path string, old, next []byte, mode fs.FileMode) error {
	if err := writeFile(path+BackupSuffix, old, 0o600); err != nil {
		return err
	}
	dir, base := filepath.Split(path)
	tmp, err := os.CreateTemp(dir, base+".my-ticket-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := fill(tmp, next, mode); err != nil {
		return err
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read settings file again: %w", err)
	}
	if !bytes.Equal(current, old) {
		return errChanged
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replace settings file: %w", err)
	}
	return nil
}

func writeFile(path string, data []byte, mode fs.FileMode) error {
	dir, base := filepath.Split(path)
	tmp, err := os.CreateTemp(dir, base+".*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := fill(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return nil
}

func fill(file *os.File, data []byte, mode fs.FileMode) error {
	_, err := file.Write(data)
	if err == nil {
		err = file.Chmod(mode)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write temporary file: %w", err)
	}
	return nil
}

// lock takes the lock directory an ADE uses for its settings file. It waits
// up to wait; a lock left by someone else is never removed here.
func lock(path string, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		err := os.Mkdir(path, 0o755)
		if err == nil {
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("take settings lock: %w", err)
		}
		if time.Now().After(deadline) {
			return nil, errors.New("settings file stays locked")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
