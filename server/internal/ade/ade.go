// Package ade builds the command that starts each agent environment (SPEC §8.5).
// Every ADE takes its model and effort differently; that difference lives here.
package ade

import "fmt"

// Names lists the ADEs a runner knows, in detection order.
func Names() []string { return []string{"claude", "pi", "agy", "codex"} }

// Command returns the argv that starts name interactively with message as its
// first prompt. prefix replaces the bare executable name (a full path, or an
// env wrapper that sets PATH); empty model or effort leaves that option out.
func Command(name string, prefix []string, model, effort, message string) ([]string, error) {
	var args []string
	switch name {
	case "claude":
		// Auto mode runs without permission prompts; anything left still blocks.
		args = []string{"--permission-mode", "auto"}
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
		args = append(args, "--mode", "auto", "-i", message)
	case "codex":
		args = []string{"--approve-for-me"}
		args = option(args, "--model", model)
		if effort != "" {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
		}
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
