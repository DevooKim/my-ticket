package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-ticket/server/internal/skill"
)

func skillCLI(home string) (*cli, *bytes.Buffer, *bytes.Buffer) {
	var out, errout bytes.Buffer
	return &cli{in: strings.NewReader(""), out: &out, errout: &errout, home: home}, &out, &errout
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSkillInstallDir(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(t.TempDir(), "skills")
	c, out, _ := skillCLI(home)
	file := filepath.Join(dir, "mt", "SKILL.md")
	for i := 0; i < 2; i++ {
		out.Reset()
		if err := c.run(context.Background(), []string{"skill", "install", "--dir", dir}); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, file); got != skill.Entry {
			t.Fatalf("run %d wrote %q", i, got)
		}
		if out.String() != file+"\n" {
			t.Fatalf("run %d printed %q", i, out.String())
		}
	}
	// --dir never touches the home folder or makes a link.
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("home changed: %v %v", entries, err)
	}
	if err := c.run(context.Background(), []string{"skill", "install", "--bad", "x"}); err == nil {
		t.Fatal("unknown option accepted")
	}
	if err := c.run(context.Background(), []string{"skill", "uninstall"}); err == nil {
		t.Fatal("unknown subcommand accepted")
	}
	if err := c.run(context.Background(), []string{"skill", "--dir", dir}); err == nil {
		t.Fatal("--dir without install accepted")
	}
}

func TestSkillInstallDefault(t *testing.T) {
	ctx := context.Background()
	t.Run("without a claude skills folder", func(t *testing.T) {
		home := t.TempDir()
		c, out, _ := skillCLI(home)
		if err := c.run(ctx, []string{"skill", "install"}); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(home, ".agents", "skills", "mt", "SKILL.md")
		if readFile(t, file) != skill.Entry || out.String() != file+"\n" {
			t.Fatalf("printed %q", out.String())
		}
		if _, err := os.Lstat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
			t.Fatalf("created .claude: %v", err)
		}
	})
	t.Run("links into claude skills and repeats", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		c, out, errout := skillCLI(home)
		link := filepath.Join(home, ".claude", "skills", "mt")
		for i := 0; i < 2; i++ {
			out.Reset()
			if err := c.run(ctx, []string{"skill", "install"}); err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(home, ".agents", "skills", "mt", "SKILL.md") + "\n" + link + "\n"
			if out.String() != want || errout.Len() != 0 {
				t.Fatalf("run %d printed %q %q", i, out.String(), errout.String())
			}
		}
		if to, err := os.Readlink(link); err != nil || to != filepath.Join("..", "..", ".agents", "skills", "mt") {
			t.Fatalf("link %q %v", to, err)
		}
		if readFile(t, filepath.Join(link, "SKILL.md")) != skill.Entry {
			t.Fatal("link does not reach the file")
		}
	})
	t.Run("leaves someone else's mt alone", func(t *testing.T) {
		home := t.TempDir()
		other := filepath.Join(home, ".claude", "skills", "mt")
		if err := os.MkdirAll(other, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(other, "SKILL.md"), []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
		// A link to somewhere else is also not ours.
		elsewhere := filepath.Join(home, ".claude", "skills", "x")
		if err := os.MkdirAll(filepath.Join(home, "elsewhere"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(home, "elsewhere"), elsewhere); err != nil {
			t.Fatal(err)
		}
		c, out, errout := skillCLI(home)
		if err := c.run(ctx, []string{"skill", "install"}); err != nil {
			t.Fatal(err)
		}
		if readFile(t, filepath.Join(other, "SKILL.md")) != "mine" {
			t.Fatal("someone else's skill was overwritten")
		}
		if !strings.Contains(errout.String(), "건드리지 않았다") || strings.Contains(out.String(), other) {
			t.Fatalf("stdout %q stderr %q", out.String(), errout.String())
		}
		if err := os.RemoveAll(other); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(home, "elsewhere"), other); err != nil {
			t.Fatal(err)
		}
		errout.Reset()
		if err := c.run(ctx, []string{"skill", "install"}); err != nil {
			t.Fatal(err)
		}
		if to, _ := os.Readlink(other); to != filepath.Join(home, "elsewhere") || !strings.Contains(errout.String(), "건드리지 않았다") {
			t.Fatalf("foreign link changed to %q: %q", to, errout.String())
		}
	})
	t.Run("json", func(t *testing.T) {
		c, out, _ := skillCLI(t.TempDir())
		if err := c.run(ctx, []string{"skill", "install", "--json"}); err != nil {
			t.Fatal(err)
		}
		var got struct{ Written, Notes []string }
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got.Written) != 1 {
			t.Fatalf("%v %q", err, out.String())
		}
	})
	t.Run("no home", func(t *testing.T) {
		c, _, _ := skillCLI("")
		if err := c.run(ctx, []string{"skill", "install"}); err == nil {
			t.Fatal("install without a home folder")
		}
	})
}

func TestSkillTexts(t *testing.T) {
	// The entry stays short and points at mt skill; the manual only names commands mt has.
	if !strings.HasPrefix(skill.Entry, "---\nname: mt\ndescription: ") || !strings.Contains(skill.Entry, "`mt skill`") {
		t.Fatalf("entry: %q", skill.Entry)
	}
	if strings.Contains(skill.Entry, "/Users/") || strings.Contains(skill.Manual, "/Users/") {
		t.Fatal("personal path in skill text")
	}
}
