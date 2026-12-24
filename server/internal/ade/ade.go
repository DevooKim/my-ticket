// Package ade builds the command that starts each agent environment (SPEC §8.5).
// Every ADE takes its model and effort differently; that difference lives here.
package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Names lists the ADEs a runner knows, in detection order.
func Names() []string { return []string{"claude", "pi", "agy", "codex", "omp"} }

// Mode is a way to run an ADE besides its default: a short name the bot owner
// picks and the label the web shows. The server stores only the name; the
// flags live here, so no free text ever reaches a command line (MY-110).
type Mode struct{ Name, Label string }

// Modes lists the modes an ADE offers after its default, which is the empty
// name. An ADE with no flag for it offers none.
func Modes(name string) []Mode {
	switch name {
	case "claude", "agy", "omp":
		return []Mode{{"bypass", "권한 확인 없음"}}
	case "codex":
		return []Mode{{"yolo", "승인·샌드박스 없음"}}
	}
	return nil
}

// ValidMode reports whether mode is the default or one of the ADE's modes.
func ValidMode(name, mode string) bool {
	return mode == "" || slices.ContainsFunc(Modes(name), func(m Mode) bool { return m.Name == mode })
}

// Command returns the argv that starts name interactively with message as its
// first prompt. prefix replaces the bare executable name (a full path, or an
// env wrapper that sets PATH); empty model or effort leaves that option out.
// mode is empty for the ADE's default or one of Modes(name). trusted is the
// folder agy takes as trusted for this session, when it is not empty.
func Command(name string, prefix []string, model, effort, mode, trusted, message string) ([]string, error) {
	if !ValidMode(name, mode) {
		return nil, fmt.Errorf("ADE %q has no mode %q", name, mode)
	}
	var args []string
	switch name {
	case "claude":
		// Auto mode runs without permission prompts; anything left still blocks.
		args = []string{"--permission-mode", "auto"}
		if mode == "bypass" {
			args = []string{"--dangerously-skip-permissions"}
		}
		args = option(args, "--model", model)
		args = option(args, "--effort", effort)
		args = append(args, message)
	case "pi":
		switch {
		case model != "" && effort != "":
			args = []string{"--model", model + ":" + effort}
		case model != "":
			args = []string{"--model", model}
		case effort != "":
			args = []string{"--thinking", effort}
		}
		args = append(args, message)
	case "agy":
		// agy model names carry the effort, so effort has no flag of its own.
		args = option(nil, "--model", model)
		if mode == "bypass" {
			args = append(args, "--dangerously-skip-permissions")
		} else {
			args = append(args, "--mode", "auto")
		}
		if trusted != "" {
			settings, err := json.Marshal(map[string][]string{"trustedWorkspaces": {trusted}})
			if err != nil {
				return nil, fmt.Errorf("agy settings: %w", err)
			}
			args = append(args, "--settings", string(settings))
		}
		args = append(args, "-i", message)
	case "codex":
		args = []string{"--approve-for-me"}
		if mode == "yolo" {
			args = []string{"--dangerously-bypass-approvals-and-sandbox"}
		}
		args = option(args, "--model", model)
		if effort != "" {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
		}
		args = append(args, message)
	case "omp":
		// omp approves tools as its own settings say, which is everything
		// unless the person chose otherwise.
		if mode == "bypass" {
			args = []string{"--auto-approve"}
		}
		args = option(args, "--model", model)
		args = option(args, "--thinking", effort)
		args = append(args, message)
	default:
		return nil, fmt.Errorf("unknown ADE %q", name)
	}
	if len(prefix) == 0 {
		prefix = []string{name}
	}
	return append(append([]string{}, prefix...), args...), nil
}

func option(args []string, flag, value string) []string {
	if value == "" {
		return args
	}
	return append(args, flag, value)
}

// TakesSettings says whether the installed agy knows --settings, which sets
// something for one session without saving it. An older one refuses to start
// with it, so its help is asked first.
func TakesSettings(ctx context.Context, prefix []string, env Env) bool {
	if len(prefix) == 0 {
		prefix = []string{"agy"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, prefix[0], append(slices.Clone(prefix[1:]), "--help")...)
	cmd.Env = env.Environ(os.Environ())
	// Some versions end with an error after printing it.
	out, _ := cmd.CombinedOutput()
	return strings.Contains(string(out), "--settings")
}
