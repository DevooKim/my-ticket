package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDirectoryListingLimit(t *testing.T) {
	home := t.TempDir()
	for i := range directoryLimit + 1 {
		if err := os.Mkdir(filepath.Join(home, fmt.Sprintf("folder-%03d", i)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	out, err := listDirectories(t.Context(), home, "")
	if err != nil || len(out.Folders) != directoryLimit || !out.Truncated {
		t.Fatalf("expected capped listing: %v, %v", out, err)
	}
	if !slices.IsSortedFunc(out.Folders, func(a, b Directory) int { return strings.Compare(a.Name, b.Name) }) {
		t.Fatal("folders are not sorted")
	}
}
