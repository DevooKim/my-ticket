package main

import (
	"encoding/json"
	"fmt"
	"sort"
)

// bootstrapRows is the part of /api/sync/bootstrap the list commands read.
type bootstrapRows struct {
	Rows struct {
		Bots     []map[string]any `json:"bots"`
		Actors   []map[string]any `json:"actors"`
		Runners  []map[string]any `json:"runners"`
		Runs     []map[string]any `json:"runs"`
		Projects []map[string]any `json:"projects"`
		Issues   []map[string]any `json:"issues"`
		Notices  []map[string]any `json:"notices"`
	} `json:"rows"`
}

// readBootstrap turns the snapshot into the rows of the command that asked
// for it (bot list, project list or inbox), encoded as JSON.
func readBootstrap(command string, data []byte, inRun string) ([]byte, error) {
	var s bootstrapRows
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("read snapshot: %w", err)
	}
	var rows []map[string]any
	switch command {
	case "project":
		rows = projectRows(s)
	case "inbox":
		rows = inboxRows(s)
	default:
		rows = botRows(s, inRun)
	}
	out, err := json.Marshal(rows)
	if err != nil {
		return nil, fmt.Errorf("encode rows: %w", err)
	}
	return out, nil
}

func botRows(s bootstrapRows, inRun string) []map[string]any {
	// An orchestrator may hand sub-issues only to bots on its own runner (SPEC §9).
	var only any
	for _, r := range s.Rows.Runs {
		if inRun != "" && r["id"] == inRun {
			only = r["runner_id"]
		}
	}
	bots := []map[string]any{}
	for _, b := range s.Rows.Bots {
		if b["deleted_at"] != nil || only != nil && b["runner_id"] != only {
			continue
		}
		for _, a := range s.Rows.Actors {
			if a["id"] == b["actor_id"] && a["deleted_at"] == nil {
				b["name"] = a["name"]
				bots = append(bots, b)
				break
			}
		}
	}
	offerChoices(bots, s.Rows.Runners)
	return bots
}

func projectRows(s bootstrapRows) []map[string]any {
	rows := []map[string]any{}
	for _, p := range s.Rows.Projects {
		if p["deleted_at"] != nil {
			continue
		}
		rows = append(rows, map[string]any{"key": p["key"], "name": p["name"], "archived": p["archived_at"] != nil})
	}
	sort.SliceStable(rows, func(i, j int) bool { return fmt.Sprint(rows[i]["key"]) < fmt.Sprint(rows[j]["key"]) })
	return rows
}

// inboxRows lists the open notices with the key of their issue or project, newest first.
func inboxRows(s bootstrapRows) []map[string]any {
	projects := map[any]map[string]any{}
	keys := map[any]string{}
	for _, p := range s.Rows.Projects {
		if p["deleted_at"] == nil {
			projects[p["id"]] = p
			keys[p["id"]], _ = p["key"].(string)
		}
	}
	issues := map[any]map[string]any{}
	for _, i := range s.Rows.Issues {
		if i["deleted_at"] == nil {
			issues[i["id"]] = i
		}
	}
	actors := map[any]string{}
	for _, a := range s.Rows.Actors {
		actors[a["id"]], _ = a["name"].(string)
	}
	rows := []map[string]any{}
	for _, n := range s.Rows.Notices {
		if n["deleted_at"] != nil || n["resolved_at"] != nil {
			continue
		}
		row := map[string]any{"type": n["type"], "body": n["body"], "in_terminal": n["in_terminal"] == true, "created_at": n["created_at"]}
		if issue, ok := issues[n["issue_id"]]; ok {
			row["title"] = issue["title"]
			if num, ok := issue["number"].(float64); ok && keys[issue["project_id"]] != "" {
				row["issue"] = fmt.Sprintf("%s-%d", keys[issue["project_id"]], int64(num))
			}
		} else if proj, ok := projects[n["project_id"]]; ok {
			row["project"] = proj["key"]
			row["title"] = proj["name"]
		}
		if name := actors[n["actor_id"]]; name != "" {
			row["actor"] = name
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool { return fmt.Sprint(rows[i]["created_at"]) > fmt.Sprint(rows[j]["created_at"]) })
	return rows
}

func (c *cli) printProjects(data []byte) error {
	var rows []struct {
		Key      string `json:"key"`
		Name     string `json:"name"`
		Archived bool   `json:"archived"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return fmt.Errorf("decode projects: %w", err)
	}
	for _, r := range rows {
		if r.Archived {
			fmt.Fprintf(c.out, "%s  %s  [보관됨]\n", r.Key, r.Name)
		} else {
			fmt.Fprintf(c.out, "%s  %s\n", r.Key, r.Name)
		}
	}
	return nil
}

func (c *cli) printInbox(data []byte) error {
	var rows []struct {
		Type       string `json:"type"`
		Issue      string `json:"issue"`
		Project    string `json:"project"`
		Title      string `json:"title"`
		Actor      string `json:"actor"`
		Body       string `json:"body"`
		InTerminal bool   `json:"in_terminal"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return fmt.Errorf("decode inbox: %w", err)
	}
	if len(rows) == 0 {
		fmt.Fprintln(c.out, "확인함이 비었다")
	}
	for _, r := range rows {
		target := r.Issue
		if target == "" {
			target = r.Project
		}
		line := fmt.Sprintf("%s  [%s]  %s", target, r.Type, r.Title)
		if r.InTerminal {
			line += "  (터미널에서만 답할 수 있음)"
		}
		fmt.Fprintln(c.out, line)
		detail := r.Body
		switch r.Type {
		case "assigned":
			if r.Actor != "" {
				detail = r.Actor + " 님이 나에게 할당"
			}
		case "added":
			if r.Actor != "" {
				detail = r.Actor + " 님이 프로젝트에 추가"
			}
		case "mention":
			if r.Actor != "" && r.Body != "" {
				detail = r.Actor + ": " + r.Body
			}
		}
		if detail != "" {
			fmt.Fprintln(c.out, "  "+detail)
		}
	}
	return nil
}
