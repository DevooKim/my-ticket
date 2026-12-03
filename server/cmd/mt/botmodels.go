package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"my-ticket/server/internal/ade"
)

// offerChoices adds what each bot's ADE can run to the rows of `mt bot list`:
// available_models for a bot that leaves its model open, available_efforts for
// one that leaves its effort open. The lists are what the bot's runner found
// on its machine (every runner's, for a bot that has none yet), so an
// orchestrator picks from models that exist. Nothing is added for an ADE no
// runner has reported on, and `models_error` says so when every runner that
// looked failed. `runner` names the bot's runner.
func offerChoices(bots, runners []map[string]any) {
	byRunner := map[any][]ade.Catalog{}
	var all []ade.Catalog
	names := map[any]any{}
	for _, runner := range runners {
		if runner["deleted_at"] != nil {
			continue
		}
		names[runner["id"]] = runner["name"]
		text, _ := runner["models"].(string)
		var list []ade.Catalog
		if json.Unmarshal([]byte(text), &list) == nil {
			byRunner[runner["id"]] = list
			all = append(all, list...)
		}
	}
	for _, bot := range bots {
		catalogs := all
		if id := bot["runner_id"]; id != nil {
			catalogs = byRunner[id]
			bot["runner"] = names[id]
		}
		name, _ := bot["ade"].(string)
		var models, efforts []string
		var failure string
		found := false
		for _, c := range catalogs {
			if c.ADE != name {
				continue
			}
			found = true
			if c.Error != "" {
				failure = c.Error
				continue
			}
			for _, m := range c.Models {
				if !slices.Contains(models, m.ID) {
					models = append(models, m.ID)
				}
			}
			for _, e := range c.Efforts {
				if !slices.Contains(efforts, e) {
					efforts = append(efforts, e)
				}
			}
		}
		if !found {
			continue
		}
		if blank(bot["model"]) {
			if len(models) > 0 {
				bot["available_models"] = models
			} else {
				bot["models_error"] = failure
			}
		}
		if blank(bot["effort"]) && len(efforts) > 0 {
			bot["available_efforts"] = efforts
		}
	}
}

func blank(value any) bool { return value == nil || value == "" }

// dash prints a missing value as "-" rather than Go's <nil>.
func dash(value any) string {
	if blank(value) {
		return "-"
	}
	return fmt.Sprint(value)
}

// printChoices writes the lists offerChoices added under a bot's line.
func printChoices(out io.Writer, row map[string]any) {
	if list, ok := row["available_models"].([]any); ok {
		fmt.Fprintf(out, "  models: %s\n", joinAny(list))
	} else if text, ok := row["models_error"].(string); ok {
		fmt.Fprintf(out, "  models: not detected (%s)\n", text)
	}
	if list, ok := row["available_efforts"].([]any); ok {
		fmt.Fprintf(out, "  efforts: %s\n", joinAny(list))
	}
}

func joinAny(list []any) string {
	parts := make([]string, len(list))
	for i, item := range list {
		parts[i] = fmt.Sprint(item)
	}
	return strings.Join(parts, ", ")
}
