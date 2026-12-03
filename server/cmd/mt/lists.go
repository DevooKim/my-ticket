package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"my-ticket/server/internal/steps"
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
		// The account's own run settings (SPEC §7.6).
		RunSettings []map[string]any `json:"run_settings"`
	} `json:"rows"`
}

func (s bootstrapRows) steps() steps.Rows {
	return steps.Rows{Projects: s.Rows.Projects, RunSettings: s.Rows.RunSettings, Bots: s.Rows.Bots, Issues: s.Rows.Issues, Runs: s.Rows.Runs}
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
		settings := steps.SettingsOf(s.steps(), p["id"])
		rows = append(rows, map[string]any{"key": p["key"], "name": p["name"], "archived": p["archived_at"] != nil,
			"approve": settings.Approve, "summary": steps.ProjectSummary(s.steps(), p)})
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
		if n["type"] == "review" {
			if a, ok := steps.ApprovalOf(s.steps(), n["run_id"]); ok {
				row["on_approve"] = a.Line()
			}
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
		Summary  string `json:"summary"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return fmt.Errorf("decode projects: %w", err)
	}
	for _, r := range rows {
		if r.Archived {
			fmt.Fprintf(c.out, "%s  %s  [보관됨]\n", r.Key, r.Name)
		} else {
			fmt.Fprintf(c.out, "%s  %s  %s\n", r.Key, r.Name, r.Summary)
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
		OnApprove  string `json:"on_approve"`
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
		case "canceled":
			if r.Actor != "" && r.Body != "" {
				detail = r.Actor + " 님이 " + r.Body + "의 실행을 취소"
			} else if r.Actor != "" {
				detail = r.Actor + " 님이 실행을 취소"
			}
		}
		if detail != "" {
			fmt.Fprintln(c.out, "  "+detail)
		}
		if r.OnApprove != "" {
			fmt.Fprintln(c.out, "  "+r.OnApprove)
		}
	}
	return nil
}

// approvalOutcome says what approving the issue key sets off, from a
// snapshot read before the approval: "main에 머지합니다." (SPEC §10.6).
// It is empty when the snapshot does not show the issue's run in review.
func approvalOutcome(data []byte, key string) string {
	var s bootstrapRows
	if json.Unmarshal(data, &s) != nil {
		return ""
	}
	keys := map[any]string{}
	for _, p := range s.Rows.Projects {
		keys[p["id"]], _ = p["key"].(string)
	}
	var issue any
	for _, i := range s.Rows.Issues {
		if n, ok := i["number"].(float64); ok && i["deleted_at"] == nil && fmt.Sprintf("%s-%d", keys[i["project_id"]], int64(n)) == key {
			issue = i["id"]
		}
	}
	var latest map[string]any
	for _, r := range s.Rows.Runs {
		if issue != nil && r["issue_id"] == issue && r["deleted_at"] == nil {
			attempt := func(row map[string]any) float64 { n, _ := row["attempt"].(float64); return n }
			if latest == nil || attempt(r) > attempt(latest) {
				latest = r
			}
		}
	}
	if latest == nil || latest["state"] != "reviewing" {
		return ""
	}
	a, ok := steps.ApprovalOf(s.steps(), latest["id"])
	if !ok {
		return ""
	}
	return strings.TrimPrefix(a.Line(), "승인하면 ") + "."
}
