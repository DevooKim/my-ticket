package ade

import (
	"slices"
	"testing"
)

func TestCommand(t *testing.T) {
	const msg = "MY-1 한 줄 답하고 멈춰라"
	tests := []struct {
		name          string
		ade           string
		prefix        []string
		model, effort string
		mode          string
		want          []string
	}{
		{"claude full", "claude", nil, "opus", "high", "", []string{"claude", "--permission-mode", "auto", "--model", "opus", "--effort", "high", msg}},
		{"claude bare", "claude", nil, "", "", "", []string{"claude", "--permission-mode", "auto", msg}},
		{"claude effort only", "claude", nil, "", "low", "", []string{"claude", "--permission-mode", "auto", "--effort", "low", msg}},
		{"pi full", "pi", nil, "openai-codex/gpt-5", "high", "", []string{"pi", "--model", "openai-codex/gpt-5:high", msg}},
		{"pi model only", "pi", nil, "openai-codex/gpt-5", "", "", []string{"pi", "--model", "openai-codex/gpt-5", msg}},
		{"pi effort only", "pi", nil, "", "medium", "", []string{"pi", "--thinking", "medium", msg}},
		{"pi bare", "pi", nil, "", "", "", []string{"pi", msg}},
		{"pi prefix", "pi", []string{"env", "PATH=/opt/node/bin:/usr/bin", "/opt/node/bin/pi"}, "", "", "", []string{"env", "PATH=/opt/node/bin:/usr/bin", "/opt/node/bin/pi", msg}},
		{"agy full", "agy", nil, "gemini-3-pro-high", "ignored", "", []string{"agy", "--model", "gemini-3-pro-high", "--mode", "auto", "-i", msg}},
		{"agy bare", "agy", nil, "", "", "", []string{"agy", "--mode", "auto", "-i", msg}},
		{"agy bypass", "agy", nil, "gemini-3-pro-high", "", "bypass", []string{"agy", "--model", "gemini-3-pro-high", "--dangerously-skip-permissions", "-i", msg}},
		{"codex full", "codex", nil, "gpt-5", "high", "", []string{"codex", "--approve-for-me", "--model", "gpt-5", "-c", `model_reasoning_effort="high"`, msg}},
		{"claude bypass", "claude", nil, "opus", "", "bypass", []string{"claude", "--dangerously-skip-permissions", "--model", "opus", msg}},
		{"codex yolo", "codex", nil, "", "", "yolo", []string{"codex", "--dangerously-bypass-approvals-and-sandbox", msg}},
		{"omp full", "omp", nil, "anthropic/claude-haiku-5-5", "high", "", []string{"omp", "--model", "anthropic/claude-haiku-5-5", "--thinking", "high", msg}},
		{"omp bare", "omp", nil, "", "", "", []string{"omp", msg}},
		{"omp bypass", "omp", nil, "", "", "bypass", []string{"omp", "--auto-approve", msg}},
		{"codex bare", "codex", nil, "", "", "", []string{"codex", "--approve-for-me", msg}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Command(tt.ade, tt.prefix, tt.model, tt.effort, tt.mode, "", msg)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("got %q\nwant %q", got, tt.want)
			}
		})
	}
	if _, err := Command("vim", nil, "", "", "", "", msg); err == nil {
		t.Fatal("unknown ADE accepted")
	}
	// A mode belongs to one ADE: no flags are built from a name another ADE offers.
	for _, bad := range [][2]string{{"claude", "yolo"}, {"codex", "bypass"}, {"pi", "bypass"}, {"agy", "yolo"}, {"claude", "--x"}} {
		if _, err := Command(bad[0], nil, "", "", bad[1], "", msg); err == nil {
			t.Fatalf("%s accepted mode %q", bad[0], bad[1])
		}
	}
}

func TestCommandDoesNotShareThePrefix(t *testing.T) {
	prefix := make([]string, 1, 8)
	prefix[0] = "/bin/claude"
	first, _ := Command("claude", prefix, "", "", "", "", "a")
	second, _ := Command("claude", prefix, "", "", "", "", "b")
	if first[len(first)-1] != "a" || second[len(second)-1] != "b" {
		t.Fatalf("prefix reused: %q %q", first, second)
	}
}

func TestAgyTrustsTheWorktreeForTheSession(t *testing.T) {
	got, err := Command("agy", nil, "", "", "", `/w/a "b"`, "hi")
	want := []string{"agy", "--mode", "auto", "--settings", `{"trustedWorkspaces":["/w/a \"b\""]}`, "-i", "hi"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q %v", got, err)
	}
	if got, _ := Command("claude", nil, "", "", "", "/w", "hi"); slices.Contains(got, "/w") {
		t.Fatalf("claude got %q", got)
	}
	ask := func(help string) bool {
		return TakesSettings(t.Context(), []string{"/bin/sh", "-c", "echo '" + help + "'; exit 1"}, nil)
	}
	if !ask("  --settings   Settings for this session only") || ask("  --model") {
		t.Fatal("--settings support")
	}
}
