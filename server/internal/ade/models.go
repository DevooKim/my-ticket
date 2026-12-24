package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Model is one model an ADE can run. ID is what the ADE's --model takes.
type Model struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	// Efforts overrides the ADE's efforts for this model; empty means the ADE's list applies.
	Efforts []string `json:"efforts,omitempty"`
}

// Catalog is what one runner found out about one ADE. Efforts is empty when
// the ADE takes no effort of its own (agy puts it in the model name). Error is
// set when detection failed, and the models are then left empty.
type Catalog struct {
	ADE     string   `json:"ade"`
	Models  []Model  `json:"models"`
	Efforts []string `json:"efforts"`
	Error   string   `json:"error,omitempty"`
}

// Exec runs argv and returns what it wrote to stdout. Tests replace it.
type Exec func(ctx context.Context, argv []string) ([]byte, error)

const (
	detectWait     = 30 * time.Second
	maxOutput      = 8 << 20
	maxModels      = 500
	maxModelLength = 200
)

// Known effort steps, from each ADE's --help; none of them can be listed by a command.
var (
	claudeEfforts = []string{"low", "medium", "high", "xhigh", "max"}
	piEfforts     = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	codexEfforts  = []string{"low", "medium", "high", "xhigh", "max"}
	ompEfforts    = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	// claudeAliases stand in for a model list, which `claude` cannot print.
	claudeAliases = []string{"fable", "opus", "sonnet", "haiku"}
)

// Detect lists the models name can run on this machine. prefix replaces the
// bare executable like in Command, so an ADE that only starts with a PATH
// wrapper is asked the same way it is started. A failure is returned inside
// the catalog, not as an error, so one broken ADE does not hide the others.
func Detect(ctx context.Context, name string, prefix []string, run Exec) Catalog {
	if run == nil {
		run = execOutput
	}
	out := Catalog{ADE: name, Models: []Model{}, Efforts: []string{}}
	if len(prefix) == 0 {
		prefix = []string{name}
	}
	ask := func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, detectWait)
		defer cancel()
		data, err := run(ctx, append(append([]string{}, prefix...), args...))
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
		}
		return data, nil
	}
	var err error
	switch name {
	case "claude":
		for _, alias := range claudeAliases {
			out.Models = append(out.Models, Model{ID: alias})
		}
		out.Efforts = claudeEfforts
	case "pi":
		var data []byte
		if data, err = ask("--list-models"); err == nil {
			out.Models, err = parsePi(data)
		}
		out.Efforts = piEfforts
	case "agy":
		var data []byte
		if data, err = ask("models"); err == nil {
			out.Models, err = parseAgy(data)
		}
	case "codex":
		var data []byte
		if data, err = ask("debug", "models"); err == nil {
			out.Models, out.Efforts, err = parseCodex(data)
		}
	case "omp":
		var data []byte
		if data, err = ask("models", "--json"); err == nil {
			out.Models, err = parseOmp(data)
		}
		out.Efforts = ompEfforts
	default:
		err = fmt.Errorf("unknown ADE %q", name)
	}
	if err != nil {
		// The models are unknown, but the efforts an ADE takes are not, so the effort field stays.
		efforts := map[string][]string{"claude": claudeEfforts, "pi": piEfforts, "codex": codexEfforts, "omp": ompEfforts}[name]
		return Catalog{ADE: name, Models: []Model{}, Efforts: append([]string{}, efforts...), Error: oneLine(err.Error())}
	}
	return out
}

func execOutput(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, errors.New("empty command")
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = &limitedWriter{w: &stdout}, &limitedWriter{w: &stderr}
	if err := cmd.Run(); err != nil {
		if text := strings.TrimSpace(stderr.String()); text != "" {
			return nil, fmt.Errorf("%w: %s", err, text)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}

// limitedWriter drops what comes after maxOutput bytes, so a runaway command cannot fill memory.
type limitedWriter struct{ w *bytes.Buffer }

func (l *limitedWriter) Write(p []byte) (int, error) {
	if room := maxOutput - l.w.Len(); room > 0 {
		l.w.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func oneLine(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 300 {
		text = text[:300]
	}
	return strings.ToValidUTF8(text, "")
}

// parsePi reads `pi --list-models`: a header row, then `provider model …` columns.
func parsePi(data []byte) ([]Model, error) {
	var models []Model
	header := false
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if !header {
			if len(fields) < 2 || fields[0] != "provider" || fields[1] != "model" {
				return nil, errors.New("unexpected model list format")
			}
			header = true
			continue
		}
		if len(fields) < 2 {
			continue
		}
		models = addModel(models, Model{ID: fields[0] + "/" + fields[1]})
	}
	if len(models) == 0 {
		return nil, errors.New("no models listed")
	}
	return models, nil
}

// parseAgy reads `agy models`: `id<TAB>label` per line. Status lines have no tab.
func parseAgy(data []byte) ([]Model, error) {
	var models []Model
	for _, line := range strings.Split(string(data), "\n") {
		id, label, ok := strings.Cut(strings.TrimRight(line, "\r"), "\t")
		id = strings.TrimSpace(id)
		if !ok || id == "" || strings.ContainsAny(id, " \t") {
			continue
		}
		models = addModel(models, Model{ID: id, Label: strings.TrimSpace(label)})
	}
	if len(models) == 0 {
		return nil, errors.New("no models listed")
	}
	return models, nil
}

// parseOmp reads `omp models --json`: the chat models omp is signed in for,
// each with the thinking levels it takes.
func parseOmp(data []byte) ([]Model, error) {
	var catalog struct {
		Models []struct {
			Selector string   `json:"selector"`
			Thinking []string `json:"thinking"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, errors.New("unexpected model list format")
	}
	var models []Model
	for _, m := range catalog.Models {
		if m.Selector != "" {
			models = addModel(models, Model{ID: m.Selector, Efforts: m.Thinking})
		}
	}
	if len(models) == 0 {
		return nil, errors.New("no models listed")
	}
	return models, nil
}

// parseCodex reads `codex debug models`, a JSON catalog. Models the picker
// hides in codex itself are left out, since codex does not offer them either.
func parseCodex(data []byte) ([]Model, []string, error) {
	var catalog struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Visibility  string `json:"visibility"`
			Levels      []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, nil, errors.New("unexpected model catalog format")
	}
	var models []Model
	var efforts []string
	for _, m := range catalog.Models {
		if m.Visibility != "list" {
			continue
		}
		model := Model{ID: m.Slug}
		if m.DisplayName != m.Slug {
			model.Label = m.DisplayName
		}
		for _, level := range m.Levels {
			model.Efforts = append(model.Efforts, level.Effort)
			if !slices.Contains(efforts, level.Effort) {
				efforts = append(efforts, level.Effort)
			}
		}
		models = addModel(models, model)
	}
	if len(models) == 0 {
		return nil, nil, errors.New("no models listed")
	}
	return models, efforts, nil
}

// addModel keeps lists small and clean: no duplicates, no oversized names, a cap on count.
func addModel(models []Model, m Model) []Model {
	if m.ID == "" || len(m.ID) > maxModelLength || len(models) >= maxModels || strings.HasPrefix(m.ID, "-") {
		return models
	}
	for _, have := range models {
		if have.ID == m.ID {
			return models
		}
	}
	m.Label = strings.ToValidUTF8(m.Label, "")
	if len(m.Label) > maxModelLength {
		m.Label = ""
	}
	return append(models, m)
}
