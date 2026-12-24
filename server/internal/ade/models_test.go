package ade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const piList = `provider      model          context  max-out  thinking  images
openai-codex  gpt-6-sol      272K     128K     yes       yes   
xai           grok-4.7       1M       30K      yes       no    
openai-codex  gpt-6-sol      272K     128K     yes       yes   
`

const agyList = "gemini-4-neon-high\tGemini 4 Neon (High)\nclaude-opus-5-5-low\tClaude Opus 5.5 (Low)\n"

const codexCatalog = `{"models":[
 {"slug":"gpt-6-astra","display_name":"GPT-6-Astra","visibility":"list","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]},
 {"slug":"gpt-5.5","display_name":"gpt-5.5","visibility":"list","supported_reasoning_levels":[{"effort":"medium"},{"effort":"high"}]},
 {"slug":"codex-auto-review","display_name":"Codex Auto Review","visibility":"hide","supported_reasoning_levels":[{"effort":"low"}]}
]}`

// fakeExec answers by the subcommand after the prefix and records each argv.
func fakeExec(answers map[string]string, calls *[][]string) Exec {
	return func(_ context.Context, argv []string) ([]byte, error) {
		*calls = append(*calls, argv)
		text, ok := answers[strings.Join(argv[len(argv)-1:], " ")]
		if !ok {
			return nil, errors.New("exit status 1")
		}
		return []byte(text), nil
	}
}

func ids(models []Model) []string {
	out := []string{}
	for _, m := range models {
		out = append(out, m.ID)
	}
	return out
}

func TestDetect(t *testing.T) {
	var calls [][]string
	run := fakeExec(map[string]string{"--list-models": piList, "models": agyList + "\n"}, &calls)
	piPrefix := []string{"env", "PATH=/opt/node/bin:/usr/bin", "/opt/node/bin/pi"}

	pi := Detect(t.Context(), "pi", piPrefix, run)
	if pi.Error != "" || !slices.Equal(ids(pi.Models), []string{"openai-codex/gpt-6-sol", "xai/grok-4.7"}) || !slices.Contains(pi.Efforts, "high") {
		t.Fatalf("pi: %+v", pi)
	}
	// The runner.toml prefix asks the same way a run starts the ADE.
	if want := append(slices.Clone(piPrefix), "--list-models"); !slices.Equal(calls[0], want) {
		t.Fatalf("pi asked %q, want %q", calls[0], want)
	}

	agy := Detect(t.Context(), "agy", nil, run)
	if agy.Error != "" || len(agy.Efforts) != 0 || !slices.Equal(ids(agy.Models), []string{"gemini-4-neon-high", "claude-opus-5-5-low"}) || agy.Models[0].Label != "Gemini 4 Neon (High)" {
		t.Fatalf("agy: %+v", agy)
	}
	if !slices.Equal(calls[1], []string{"agy", "models"}) {
		t.Fatalf("agy asked %q", calls[1])
	}

	run = fakeExec(map[string]string{"models": codexCatalog}, &calls)
	codex := Detect(t.Context(), "codex", nil, run)
	if codex.Error != "" || !slices.Equal(ids(codex.Models), []string{"gpt-6-astra", "gpt-5.5"}) {
		t.Fatalf("codex: %+v", codex)
	}
	if !slices.Equal(codex.Models[0].Efforts, []string{"low", "high"}) || codex.Models[1].Label != "" || !slices.Equal(codex.Efforts, []string{"low", "high", "medium"}) {
		t.Fatalf("codex efforts: %+v", codex)
	}

	run = fakeExec(map[string]string{"--json": `{"models":[{"provider":"acme","id":"fast-1","selector":"acme/fast-1","name":"Fast","thinking":["low","high"]},{"selector":"acme/plain","thinking":null}]}`}, &calls)
	omp := Detect(t.Context(), "omp", nil, run)
	if omp.Error != "" || !slices.Equal(ids(omp.Models), []string{"acme/fast-1", "acme/plain"}) || !slices.Equal(omp.Models[0].Efforts, []string{"low", "high"}) || !slices.Contains(omp.Efforts, "minimal") {
		t.Fatalf("omp: %+v", omp)
	}

	// claude has no list command, so it never runs anything.
	calls = nil
	claude := Detect(t.Context(), "claude", nil, run)
	if len(calls) != 0 || claude.Error != "" || !slices.Contains(ids(claude.Models), "opus") || !slices.Contains(claude.Efforts, "xhigh") {
		t.Fatalf("claude: %+v calls %v", claude, calls)
	}
}

func TestDetectFailuresStayInTheCatalog(t *testing.T) {
	var calls [][]string
	for _, tt := range []struct {
		name, ade, out string
	}{
		{"command fails", "agy", ""},
		{"pi without header", "pi", "No models available.\n"},
		{"agy only status lines", "agy", "Fetching available models...\n"},
		{"omp not json", "omp", "<html>"},
		{"omp nothing listed", "omp", `{"models":[]}`},
		{"codex not json", "codex", "<html>"},
		{"codex nothing listed", "codex", `{"models":[{"slug":"x","visibility":"hide"}]}`},
		{"unknown ADE", "vim", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			answers := map[string]string{}
			if tt.out != "" {
				answers = map[string]string{"--list-models": tt.out, "models": tt.out, "--json": tt.out}
			}
			got := Detect(t.Context(), tt.ade, nil, fakeExec(answers, &calls))
			if got.Error == "" || len(got.Models) != 0 || got.Models == nil || got.Efforts == nil {
				t.Fatalf("catalog %+v", got)
			}
			// What an ADE takes as effort does not depend on the list, so a failure keeps it.
			if want := tt.ade != "agy" && tt.ade != "vim"; want != (len(got.Efforts) > 0) {
				t.Fatalf("efforts after a failure: %+v", got)
			}
		})
	}
}

// A fake pi that needs its PATH to find node, like the real one under launchd.
func TestDetectRunsTheConfiguredCommand(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\n[ \"$FAKE_NODE\" = ok ] || { echo 'env: node: No such file or directory' >&2; exit 127; }\nprintf 'provider model context\\nacme fast-1 1K\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "pi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	bare := Detect(t.Context(), "pi", []string{filepath.Join(dir, "pi")}, nil)
	if !strings.Contains(bare.Error, "node") || len(bare.Models) != 0 {
		t.Fatalf("bare pi: %+v", bare)
	}
	wrapped := Detect(t.Context(), "pi", []string{"env", "FAKE_NODE=ok", filepath.Join(dir, "pi")}, nil)
	if wrapped.Error != "" || !slices.Equal(ids(wrapped.Models), []string{"acme/fast-1"}) {
		t.Fatalf("wrapped pi: %+v", wrapped)
	}
}

func TestDetectKeepsListsSmall(t *testing.T) {
	var list strings.Builder
	list.WriteString("provider model\n")
	for i := range 600 {
		list.WriteString("acme m" + strings.Repeat("x", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676)) + "\n")
	}
	list.WriteString("acme " + strings.Repeat("y", 300) + "\n")
	got, err := parsePi([]byte(list.String()))
	if err != nil || len(got) != maxModels {
		t.Fatalf("%d models, %v", len(got), err)
	}
	for _, m := range got {
		if len(m.ID) > maxModelLength {
			t.Fatalf("kept %q", m.ID)
		}
	}
}

// What a picked model and effort start with: the same values Detect offers.
func TestPickedModelStartsTheADE(t *testing.T) {
	const msg = "MY-1 go"
	var calls [][]string
	run := fakeExec(map[string]string{"--list-models": piList, "models": agyList}, &calls)
	pi := Detect(t.Context(), "pi", nil, run)
	got, err := Command("pi", nil, pi.Models[0].ID, pi.Efforts[3], "", "", msg)
	if want := []string{"pi", "--model", "openai-codex/gpt-6-sol:high", msg}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("pi: %q %v", got, err)
	}
	agy := Detect(t.Context(), "agy", nil, run)
	got, err = Command("agy", nil, agy.Models[1].ID, "", "", "", msg)
	if want := []string{"agy", "--model", "claude-opus-5-5-low", "--mode", "auto", "-i", msg}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("agy: %q %v", got, err)
	}
	run = fakeExec(map[string]string{"models": codexCatalog}, &calls)
	codex := Detect(t.Context(), "codex", nil, run)
	got, err = Command("codex", nil, codex.Models[0].ID, codex.Models[0].Efforts[1], "", "", msg)
	if want := []string{"codex", "--approve-for-me", "--model", "gpt-6-astra", "-c", `model_reasoning_effort="high"`, msg}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("codex: %q %v", got, err)
	}
	claude := Detect(t.Context(), "claude", nil, run)
	got, err = Command("claude", nil, claude.Models[1].ID, claude.Efforts[2], "", "", msg)
	if want := []string{"claude", "--permission-mode", "auto", "--model", "opus", "--effort", "high", msg}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("claude: %q %v", got, err)
	}
}
