package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/skill"
)

// skillCommand prints the manual that fits where it is called: a bot inside a
// run's worktree gets its own manual, anyone else the one for a person's agent.
// `install` writes the entry file; it needs no login.
func (c *cli) skillCommand(p []string, opts map[string]string, jsonOut bool, profileFlag string) error {
	if len(p) == 2 && p[1] == "install" {
		for k := range opts {
			if k != "dir" {
				return fmt.Errorf("unknown option --%s", k)
			}
		}
		return c.skillInstall(opts["dir"], jsonOut)
	}
	if len(p) != 1 || len(opts) != 0 {
		return errors.New("사용법: mt skill | mt skill install [--dir DIR]")
	}
	text := skill.Manual
	if _, err := c.findRun(); err == nil || inRunWorktree() {
		text = brief.Skill
	} else {
		line, err := c.profileLine(profileFlag)
		if err != nil {
			return err
		}
		text = line + text
	}
	_, err := fmt.Fprint(c.out, text)
	return err
}

// profileLine is the manual's first line: which profile mt uses here and why.
// It is left out with one profile or none (the skill needs no login). Only a
// profile named by --profile or MT_PROFILE that does not exist is an error.
func (c *cli) profileLine(flag string) (string, error) {
	f, err := c.readProfiles()
	if err != nil || len(f.Names) == 0 {
		return "", nil
	}
	choice, err := c.pick(flag)
	if err != nil {
		if flag != "" || os.Getenv("MT_PROFILE") != "" {
			return "", err
		}
		return "", nil
	}
	if len(f.Names) < 2 {
		return "", nil
	}
	return "프로필: " + choice.Name + " (" + choice.Reason + ")\n\n", nil
}

// skillInstall writes <dir>/mt/SKILL.md. Without --dir it writes under
// ~/.agents/skills and, when ~/.claude/skills exists, links mt there so Claude
// Code finds the same file. Running it again gives the same result.
func (c *cli) skillInstall(dir string, jsonOut bool) error {
	link := ""
	if dir == "" {
		if c.home == "" {
			return errors.New("홈 폴더를 알 수 없다. --dir로 폴더를 정한다")
		}
		dir = filepath.Join(c.home, ".agents", "skills")
		link = filepath.Join(c.home, ".claude", "skills")
	}
	target := filepath.Join(dir, "mt")
	if err := os.MkdirAll(target, 0o755); err != nil {
		return fmt.Errorf("create skill folder: %w", err)
	}
	file := filepath.Join(target, "SKILL.md")
	if err := os.WriteFile(file, []byte(skill.Entry), 0o644); err != nil {
		return fmt.Errorf("write skill file: %w", err)
	}
	written, notes := []string{file}, []string{}
	if link != "" {
		if info, err := os.Stat(link); err == nil && info.IsDir() {
			made, note, err := linkSkill(filepath.Join(link, "mt"), target)
			if err != nil {
				return err
			}
			if made != "" {
				written = append(written, made)
			}
			if note != "" {
				notes = append(notes, note)
			}
		}
	}
	if jsonOut {
		return json.NewEncoder(c.out).Encode(map[string]any{"written": written, "notes": notes})
	}
	for _, path := range written {
		fmt.Fprintln(c.out, path)
	}
	for _, note := range notes {
		fmt.Fprintln(c.errout, note)
	}
	return nil
}

// linkSkill makes link a relative symlink to target. It returns the link's path
// when it is ours (made now or already there), and a note instead when
// something else sits at link: that is never touched.
func linkSkill(link, target string) (string, string, error) {
	rel, err := filepath.Rel(filepath.Dir(link), target)
	if err != nil {
		return "", "", fmt.Errorf("relative link: %w", err)
	}
	if _, err := os.Lstat(link); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", "", fmt.Errorf("check %s: %w", link, err)
		}
		if err := os.Symlink(rel, link); err != nil {
			return "", "", fmt.Errorf("link skill: %w", err)
		}
		return link, "", nil
	}
	if got, err := os.Readlink(link); err == nil && got == rel {
		return link, "", nil
	}
	return "", "건너뜀: " + link + "가 이미 있고 mt가 만든 링크가 아니라서 건드리지 않았다", nil
}
