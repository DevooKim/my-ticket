package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	directoryLimit   = 200
	directoryTimeout = 2 * time.Second
	// Keep blocked filesystem calls bounded even across distinct paths.
	directoryInFlightLimit = 4
)

// DirectoryPermissionRequired is the protocol error for a denied or stalled read.
const DirectoryPermissionRequired = "folder permission required"

// DirectoryListing gives a folder and its visible child folders, never files.
type DirectoryListing struct {
	Path      string      `json:"path"`
	Parent    string      `json:"parent,omitempty"`
	Git       bool        `json:"git"`
	Folders   []Directory `json:"folders"`
	Truncated bool        `json:"truncated"`
}

type Directory struct {
	Name string `json:"name"`
	Git  bool   `json:"git"`
}

func (s *session) directories(msg Message) {
	out, err := s.r.browseDirectories(s.ctx, msg.Body)
	reply := Message{T: TypeDirectories, ID: msg.ID, Directories: out}
	if err != nil {
		// Don't disclose OS errors or paths outside the listing.
		reply.Error = "folder unavailable"
		if errors.Is(err, os.ErrPermission) || errors.Is(err, context.DeadlineExceeded) {
			reply.Error = DirectoryPermissionRequired
		}
	}
	s.report(reply)
}

func (r *Runner) browseDirectories(ctx context.Context, path string) (*DirectoryListing, error) {
	home, rel, err := directoryPath(r.HomeDir, path)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	read := r.directoryReads[rel]
	if read == nil {
		if len(r.directoryReads) >= directoryInFlightLimit {
			r.mu.Unlock()
			return nil, errors.New("too many directory reads")
		}
		if r.directoryReads == nil {
			r.directoryReads = make(map[string]*directoryRead)
		}
		read = &directoryRead{done: make(chan struct{}), deadline: time.Now().Add(directoryTimeout)}
		r.directoryReads[rel] = read
		go r.readDirectory(ctx, home, rel, read)
	}
	r.mu.Unlock()

	wait, cancel := context.WithDeadline(ctx, read.deadline)
	defer cancel()
	select {
	case <-wait.Done():
		return nil, wait.Err()
	case <-read.done:
		if err := wait.Err(); err != nil {
			return nil, err
		}
		return read.listing, read.err
	}
}

type directoryRead struct {
	done     chan struct{}
	deadline time.Time
	listing  *DirectoryListing
	err      error
}

func (r *Runner) readDirectory(ctx context.Context, home, rel string, read *directoryRead) {
	ctx, cancel := context.WithDeadline(ctx, read.deadline)
	defer cancel()
	list := r.listDirectories
	if list == nil {
		list = listDirectories
	}
	if read.err = ctx.Err(); read.err == nil {
		read.listing, read.err = list(ctx, home, rel)
	}
	// A timed-out request can still be blocked in the filesystem.
	r.mu.Lock()
	delete(r.directoryReads, rel)
	close(read.done)
	r.mu.Unlock()
}

func directoryPath(home, path string) (string, string, error) {
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", "", fmt.Errorf("find home folder: %w", err)
		}
	}
	if !filepath.IsAbs(home) {
		return "", "", errors.New("home folder must be absolute")
	}
	home = filepath.Clean(home)
	if path == "" {
		path = home
	}
	if !filepath.IsAbs(path) || slices.Contains(strings.Split(filepath.ToSlash(path), "/"), "..") {
		return "", "", errors.New("invalid folder path")
	}
	rel, err := filepath.Rel(home, path)
	if err != nil {
		return "", "", fmt.Errorf("resolve folder: %w", err)
	}
	if !filepath.IsLocal(rel) {
		return "", "", errors.New("folder outside home")
	}
	if rel != "." {
		parts := strings.Split(filepath.ToSlash(rel), "/")
		for _, part := range parts {
			if strings.HasPrefix(part, ".") {
				return "", "", errors.New("hidden folder")
			}
		}
		if protectedHomeFolder(parts[0]) {
			return "", "", os.ErrPermission
		}
	}
	return home, rel, nil
}

func protectedHomeFolder(name string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	switch strings.ToLower(name) {
	case "desktop", "documents", "downloads", "library", "movies", "music", "pictures", "public", "applications":
		return true
	}
	return false
}

func listDirectories(ctx context.Context, home, rel string) (*DirectoryListing, error) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, fmt.Errorf("open home: %w", err)
	}
	defer root.Close()
	folder, err := root.OpenRoot(rel)
	if err != nil {
		return nil, fmt.Errorf("open folder: %w", err)
	}
	defer folder.Close()
	dir, err := folder.Open(".")
	if err != nil {
		return nil, fmt.Errorf("read folder: %w", err)
	}
	defer dir.Close()

	out := &DirectoryListing{Path: filepath.Join(home, rel), Git: gitFolder(folder, "."), Folders: []Directory{}}
	if rel != "." {
		out.Parent = filepath.Dir(out.Path)
	}
	for !out.Truncated {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := dir.ReadDir(64)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := entry.Name()
			if !entry.IsDir() || strings.HasPrefix(name, ".") || !utf8.ValidString(name) || (rel == "." && protectedHomeFolder(name)) {
				continue
			}
			if len(out.Folders) == directoryLimit {
				out.Truncated = true
				break
			}
			// Probing inside home children can trigger a macOS privacy prompt.
			out.Folders = append(out.Folders, Directory{Name: name, Git: rel != "." && gitFolder(folder, name)})
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read folder entries: %w", err)
		}
	}
	slices.SortFunc(out.Folders, func(a, b Directory) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func gitFolder(root *os.Root, name string) bool {
	// shortcut: detect local .git directories by metadata only; gitfiles need a separately validated reader.
	path := filepath.Join(name, ".git")
	if info, err := root.Lstat(path); err != nil || !info.IsDir() {
		return false
	}
	head, err := root.Lstat(filepath.Join(path, "HEAD"))
	if err != nil || !head.Mode().IsRegular() {
		return false
	}
	objects, err := root.Lstat(filepath.Join(path, "objects"))
	return err == nil && objects.IsDir()
}
