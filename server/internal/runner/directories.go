package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const directoryLimit = 200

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
	ctx, cancel := context.WithTimeout(s.ctx, 4*time.Second)
	defer cancel()
	out, err := listDirectories(ctx, s.r.HomeDir, msg.Body)
	if err != nil {
		// Don't disclose OS errors or paths outside the listing.
		s.report(Message{T: TypeDirectories, ID: msg.ID, Error: "folder unavailable"})
		return
	}
	s.report(Message{T: TypeDirectories, ID: msg.ID, Directories: out})
}

func listDirectories(ctx context.Context, home, path string) (*DirectoryListing, error) {
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("find home folder: %w", err)
		}
	}
	if !filepath.IsAbs(home) {
		return nil, errors.New("home folder must be absolute")
	}
	home = filepath.Clean(home)
	if path == "" {
		path = home
	}
	if !filepath.IsAbs(path) || slices.Contains(strings.Split(filepath.ToSlash(path), "/"), "..") {
		return nil, errors.New("invalid folder path")
	}
	rel, err := filepath.Rel(home, path)
	if err != nil {
		return nil, fmt.Errorf("resolve folder: %w", err)
	}
	if !filepath.IsLocal(rel) {
		return nil, errors.New("folder outside home")
	}
	if rel != "." {
		for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
			if strings.HasPrefix(part, ".") {
				return nil, errors.New("hidden folder")
			}
		}
	}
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
			name := entry.Name()
			if !entry.IsDir() || strings.HasPrefix(name, ".") || !utf8.ValidString(name) {
				continue
			}
			if len(out.Folders) == directoryLimit {
				out.Truncated = true
				break
			}
			out.Folders = append(out.Folders, Directory{Name: name, Git: gitFolder(folder, name)})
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
