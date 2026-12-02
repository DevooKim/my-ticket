package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

type v1Row map[string]any
type v1Rows struct{ Body []v1Row }
type v1Issue struct{ Body v1Row }
type v1Key struct {
	Key string `path:"key"`
}
type v1List struct {
	Project  string `query:"project"`
	Status   string `query:"status"`
	Assignee string `query:"assignee"`
	Parent   string `query:"parent"`
}
type v1Create struct{ Body map[string]any }
type v1Update struct {
	Key  string `path:"key"`
	Body map[string]any
}

func v1Snapshot(ctx context.Context, store *mtsync.Store) (map[string][]v1Row, error) {
	snapshot, err := store.Bootstrap(ctx)
	if err != nil {
		return nil, syncError(ctx, err)
	}
	rows := make(map[string][]v1Row, len(snapshot.Rows))
	for table, values := range snapshot.Rows {
		for _, value := range values {
			var row v1Row
			if err := json.Unmarshal(value, &row); err != nil {
				return nil, syncError(ctx, err)
			}
			if row["deleted_at"] == nil {
				rows[table] = append(rows[table], row)
			}
		}
	}
	return rows, nil
}
func v1String(v any) string { s, _ := v.(string); return s }
func v1IssueKey(rows map[string][]v1Row, issue v1Row) string {
	number, ok := issue["number"].(float64)
	if !ok {
		return ""
	}
	for _, p := range rows["projects"] {
		if p["id"] == issue["project_id"] {
			return fmt.Sprintf("%s-%.0f", v1String(p["key"]), number)
		}
	}
	return ""
}
func v1FindIssue(rows map[string][]v1Row, key string) v1Row {
	for _, row := range rows["issues"] {
		if v1IssueKey(rows, row) == strings.ToUpper(key) {
			return row
		}
	}
	return nil
}
func v1Lookup(rows map[string][]v1Row, table, field, value string) string {
	for _, row := range rows[table] {
		if v1String(row[field]) == value || v1String(row["id"]) == value {
			return v1String(row["id"])
		}
	}
	return ""
}
func v1Expand(rows map[string][]v1Row, issue v1Row) v1Row {
	out := v1Row{}
	for k, v := range issue {
		out[k] = v
	}
	out["key"] = v1IssueKey(rows, issue)
	return out
}
func v1Apply(ctx context.Context, store *mtsync.Store, name string, args map[string]any) error {
	id, err := uuid.NewV7()
	if err != nil {
		return syncError(ctx, err)
	}
	data, err := json.Marshal(args)
	if err != nil {
		return huma.Error400BadRequest("invalid request")
	}
	result, err := mutate.New(store).Apply(ctx, mutate.Request{ID: id.String(), Name: name, Args: data})
	if err != nil {
		return syncError(ctx, err)
	}
	if !result.OK {
		return huma.Error400BadRequest(result.Error)
	}
	return nil
}
func v1Prepare(rows map[string][]v1Row, values map[string]any) error {
	for _, ref := range []struct{ field, table, lookup string }{{"project_id", "projects", "key"}, {"assignee_id", "actors", "name"}, {"parent_id", "issues", "key"}} {
		v, ok := values[ref.field]
		if !ok || v == nil {
			continue
		}
		name, ok := v.(string)
		if !ok {
			return huma.Error400BadRequest("invalid " + ref.field)
		}
		var id string
		if ref.table == "issues" {
			if row := v1FindIssue(rows, name); row != nil {
				id = v1String(row["id"])
			}
		} else {
			id = v1Lookup(rows, ref.table, ref.lookup, name)
		}
		if id == "" {
			return huma.Error400BadRequest(ref.field + " not found")
		}
		values[ref.field] = id
	}
	return nil
}

// v1Blockers pops blocked_by (issue keys) from a request body and resolves it to issue IDs.
func v1Blockers(rows map[string][]v1Row, values map[string]any) ([]string, error) {
	raw, ok := values["blocked_by"]
	if !ok {
		return nil, nil
	}
	delete(values, "blocked_by")
	keys, ok := raw.([]any)
	if !ok {
		return nil, huma.Error400BadRequest("invalid blocked_by")
	}
	ids := make([]string, 0, len(keys))
	for _, value := range keys {
		key, ok := value.(string)
		issue := v1FindIssue(rows, key)
		if !ok || issue == nil {
			return nil, huma.Error400BadRequest("blocked_by issue not found")
		}
		ids = append(ids, v1String(issue["id"]))
	}
	return ids, nil
}

func RegisterV1(api huma.API, store *mtsync.Store) {
	huma.Get(api, "/api/v1/issues", func(ctx context.Context, in *v1List) (*v1Rows, error) {
		rows, err := v1Snapshot(ctx, store)
		if err != nil {
			return nil, err
		}
		out := &v1Rows{Body: []v1Row{}}
		for _, issue := range rows["issues"] {
			key := v1IssueKey(rows, issue)
			if in.Project != "" && !strings.HasPrefix(key, strings.ToUpper(in.Project)+"-") || in.Status != "" && issue["status"] != in.Status {
				continue
			}
			if in.Assignee != "" {
				assignee := v1Lookup(rows, "actors", "name", in.Assignee)
				if assignee == "" || assignee != v1String(issue["assignee_id"]) {
					continue
				}
			}
			if in.Parent != "" {
				parent := v1FindIssue(rows, in.Parent)
				if parent == nil || parent["id"] != issue["parent_id"] {
					continue
				}
			}
			out.Body = append(out.Body, v1Expand(rows, issue))
		}
		return out, nil
	}, func(op *huma.Operation) { op.OperationID = "v1-list-issues" })
	huma.Get(api, "/api/v1/issues/{key}", func(ctx context.Context, in *v1Key) (*v1Issue, error) {
		rows, err := v1Snapshot(ctx, store)
		if err != nil {
			return nil, err
		}
		issue := v1FindIssue(rows, in.Key)
		if issue == nil {
			return nil, huma.Error404NotFound("issue not found")
		}
		out := v1Expand(rows, issue)
		comments := []v1Row{}
		children := []v1Row{}
		relations := []v1Row{}
		for _, r := range rows["comments"] {
			if r["issue_id"] == issue["id"] {
				comments = append(comments, r)
			}
		}
		for _, r := range rows["issues"] {
			if r["parent_id"] == issue["id"] {
				children = append(children, v1Expand(rows, r))
			}
		}
		for _, r := range rows["relations"] {
			if r["issue_id"] == issue["id"] || r["other_id"] == issue["id"] {
				for _, target := range rows["issues"] {
					if target["id"] == r["issue_id"] {
						r["issue_key"] = v1IssueKey(rows, target)
					}
					if target["id"] == r["other_id"] {
						r["other_key"] = v1IssueKey(rows, target)
					}
				}
				relations = append(relations, r)
			}
		}
		out["comments"], out["children"], out["relations"] = comments, children, relations
		return &v1Issue{Body: out}, nil
	}, func(op *huma.Operation) { op.OperationID = "v1-get-issue" })
	huma.Post(api, "/api/v1/issues", func(ctx context.Context, in *v1Create) (*v1Issue, error) {
		rows, err := v1Snapshot(ctx, store)
		if err != nil {
			return nil, err
		}
		if in.Body == nil {
			return nil, huma.Error400BadRequest("issue body is required")
		}
		blockers, err := v1Blockers(rows, in.Body)
		if err != nil {
			return nil, err
		}
		if err = v1Prepare(rows, in.Body); err != nil {
			return nil, err
		}
		id, err := uuid.NewV7()
		if err != nil {
			return nil, syncError(ctx, err)
		}
		in.Body["id"] = id.String()
		if len(blockers) > 0 {
			// Created with the issue so a blocked issue never gets a run first.
			in.Body["blocked_by"] = blockers
		}
		if err = v1Apply(ctx, store, "issue.create", in.Body); err != nil {
			return nil, err
		}
		rows, err = v1Snapshot(ctx, store)
		if err != nil {
			return nil, err
		}
		for _, r := range rows["issues"] {
			if r["id"] == id.String() {
				return &v1Issue{Body: v1Expand(rows, r)}, nil
			}
		}
		return nil, huma.Error500InternalServerError("issue not found after creation")
	}, func(op *huma.Operation) { op.OperationID = "v1-create-issue" })
	huma.Patch(api, "/api/v1/issues/{key}", func(ctx context.Context, in *v1Update) (*v1Issue, error) {
		rows, err := v1Snapshot(ctx, store)
		if err != nil {
			return nil, err
		}
		issue := v1FindIssue(rows, in.Key)
		if issue == nil {
			return nil, huma.Error404NotFound("issue not found")
		}
		blockers, err := v1Blockers(rows, in.Body)
		if err != nil {
			return nil, err
		}
		if err = v1Prepare(rows, in.Body); err != nil {
			return nil, err
		}
		for _, blocker := range blockers {
			relation, err := uuid.NewV7()
			if err != nil {
				return nil, syncError(ctx, err)
			}
			args := map[string]any{"id": relation.String(), "issue_id": blocker, "other_id": issue["id"], "type": "blocks"}
			if err = v1Apply(ctx, store, "relation.create", args); err != nil {
				return nil, err
			}
		}
		if len(in.Body) > 0 {
			if err = v1Apply(ctx, store, "issue.update", map[string]any{"id": issue["id"], "patch": in.Body}); err != nil {
				return nil, err
			}
		}
		rows, err = v1Snapshot(ctx, store)
		if err != nil {
			return nil, err
		}
		for _, row := range rows["issues"] {
			if row["id"] == issue["id"] {
				return &v1Issue{Body: v1Expand(rows, row)}, nil
			}
		}
		return nil, huma.Error404NotFound("issue no longer exists")
	}, func(op *huma.Operation) { op.OperationID = "v1-update-issue" })
	huma.Post(api, "/api/v1/issues/{key}/comments", func(ctx context.Context, in *v1Update) (*v1Issue, error) {
		rows, err := v1Snapshot(ctx, store)
		if err != nil {
			return nil, err
		}
		issue := v1FindIssue(rows, in.Key)
		if issue == nil {
			return nil, huma.Error404NotFound("issue not found")
		}
		id, err := uuid.NewV7()
		if err != nil {
			return nil, syncError(ctx, err)
		}
		if len(in.Body) != 1 {
			return nil, huma.Error400BadRequest("comment requires only body")
		}
		args := map[string]any{"id": id.String(), "issue_id": issue["id"], "body": in.Body["body"]}
		if err = v1Apply(ctx, store, "comment.create", args); err != nil {
			return nil, err
		}
		return &v1Issue{Body: args}, nil
	}, func(op *huma.Operation) { op.OperationID = "v1-create-comment" })
}
