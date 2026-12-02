package api

import (
	"context"
	"encoding/json"
	"errors"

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
type v1Text struct {
	Key  string `path:"key"`
	Body struct {
		Body string `json:"body" minLength:"1"`
	}
}
type v1Update struct {
	Key  string `path:"key"`
	Body map[string]any
}

func v1String(v any) string { s, _ := v.(string); return s }

func v1Wrap(rows []mtsync.Row) []v1Row {
	out := make([]v1Row, len(rows))
	for i, row := range rows {
		out[i] = row
	}
	return out
}

func v1Lookup(ctx context.Context, store *mtsync.Store, kind, value string) (string, error) {
	id, err := store.LookupID(ctx, kind, value)
	if err != nil {
		return "", syncError(ctx, err)
	}
	return id, nil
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
func v1Prepare(ctx context.Context, store *mtsync.Store, values map[string]any) error {
	for _, ref := range []struct{ field, kind string }{{"project_id", mtsync.RefProject}, {"assignee_id", mtsync.RefActor}, {"parent_id", mtsync.RefIssue}} {
		v, ok := values[ref.field]
		if !ok || v == nil {
			continue
		}
		name, ok := v.(string)
		if !ok {
			return huma.Error400BadRequest("invalid " + ref.field)
		}
		id, err := v1Lookup(ctx, store, ref.kind, name)
		if err != nil {
			return err
		}
		if id == "" {
			return huma.Error400BadRequest(ref.field + " not found")
		}
		values[ref.field] = id
	}
	return nil
}

// v1Blockers pops blocked_by (issue keys) from a request body and resolves it to issue IDs.
func v1Blockers(ctx context.Context, store *mtsync.Store, values map[string]any) ([]string, error) {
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
		if !ok {
			return nil, huma.Error400BadRequest("blocked_by issue not found")
		}
		id, err := v1Lookup(ctx, store, mtsync.RefIssue, key)
		if err != nil {
			return nil, err
		}
		if id == "" {
			return nil, huma.Error400BadRequest("blocked_by issue not found")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func RegisterV1(api huma.API, store *mtsync.Store) {
	huma.Get(api, "/api/v1/issues", func(ctx context.Context, in *v1List) (*v1Rows, error) {
		rows, err := store.ListIssues(ctx, mtsync.IssueFilter{Project: in.Project, Status: in.Status, Assignee: in.Assignee, Parent: in.Parent})
		if err != nil {
			return nil, syncError(ctx, err)
		}
		return &v1Rows{Body: v1Wrap(rows)}, nil
	}, func(op *huma.Operation) { op.OperationID = "v1-list-issues" })
	huma.Get(api, "/api/v1/issues/{key}", func(ctx context.Context, in *v1Key) (*v1Issue, error) {
		detail, err := store.IssueDetailByKey(ctx, in.Key)
		if errors.Is(err, mtsync.ErrIssueNotFound) {
			return nil, huma.Error404NotFound("issue not found")
		}
		if err != nil {
			return nil, syncError(ctx, err)
		}
		out := v1Row(detail.Issue)
		out["comments"], out["children"], out["relations"] = detail.Comments, detail.Children, detail.Relations
		return &v1Issue{Body: out}, nil
	}, func(op *huma.Operation) { op.OperationID = "v1-get-issue" })
	huma.Post(api, "/api/v1/issues", func(ctx context.Context, in *v1Create) (*v1Issue, error) {
		if in.Body == nil {
			return nil, huma.Error400BadRequest("issue body is required")
		}
		blockers, err := v1Blockers(ctx, store, in.Body)
		if err != nil {
			return nil, err
		}
		if err = v1Prepare(ctx, store, in.Body); err != nil {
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
		created, err := store.IssueByID(ctx, id.String())
		if errors.Is(err, mtsync.ErrIssueNotFound) {
			return nil, huma.Error500InternalServerError("issue not found after creation")
		}
		if err != nil {
			return nil, syncError(ctx, err)
		}
		return &v1Issue{Body: created}, nil
	}, func(op *huma.Operation) { op.OperationID = "v1-create-issue" })
	huma.Patch(api, "/api/v1/issues/{key}", func(ctx context.Context, in *v1Update) (*v1Issue, error) {
		issueID, err := v1Lookup(ctx, store, mtsync.RefIssue, in.Key)
		if err != nil {
			return nil, err
		}
		if issueID == "" {
			return nil, huma.Error404NotFound("issue not found")
		}
		blockers, err := v1Blockers(ctx, store, in.Body)
		if err != nil {
			return nil, err
		}
		if err = v1Prepare(ctx, store, in.Body); err != nil {
			return nil, err
		}
		for _, blocker := range blockers {
			relation, err := uuid.NewV7()
			if err != nil {
				return nil, syncError(ctx, err)
			}
			args := map[string]any{"id": relation.String(), "issue_id": blocker, "other_id": issueID, "type": "blocks"}
			if err = v1Apply(ctx, store, "relation.create", args); err != nil {
				return nil, err
			}
		}
		if len(in.Body) > 0 {
			if err = v1Apply(ctx, store, "issue.update", map[string]any{"id": issueID, "patch": in.Body}); err != nil {
				return nil, err
			}
		}
		updated, err := store.IssueByID(ctx, issueID)
		if errors.Is(err, mtsync.ErrIssueNotFound) {
			return nil, huma.Error404NotFound("issue no longer exists")
		}
		if err != nil {
			return nil, syncError(ctx, err)
		}
		return &v1Issue{Body: updated}, nil
	}, func(op *huma.Operation) { op.OperationID = "v1-update-issue" })
	// A reviewer bot handles its sub-issues with these (SPEC §8.7, §9). They
	// apply the same mutations as the web's buttons.
	review := func(ctx context.Context, key, name string, args func(issue string) (map[string]any, error)) (*v1Issue, error) {
		issueID, err := v1Lookup(ctx, store, mtsync.RefIssue, key)
		if err != nil {
			return nil, err
		}
		if issueID == "" {
			return nil, huma.Error404NotFound("issue not found")
		}
		values, err := args(issueID)
		if err != nil {
			return nil, err
		}
		if err = v1Apply(ctx, store, name, values); err != nil {
			return nil, err
		}
		row, err := store.IssueByID(ctx, issueID)
		if err != nil {
			return nil, syncError(ctx, err)
		}
		return &v1Issue{Body: row}, nil
	}
	huma.Post(api, "/api/v1/issues/{key}/approve", func(ctx context.Context, in *v1Key) (*v1Issue, error) {
		return review(ctx, in.Key, "issue.approve", func(issue string) (map[string]any, error) {
			return map[string]any{"id": issue}, nil
		})
	}, func(op *huma.Operation) { op.OperationID = "v1-approve-issue" })
	huma.Post(api, "/api/v1/issues/{key}/rework", func(ctx context.Context, in *v1Text) (*v1Issue, error) {
		return review(ctx, in.Key, "issue.rework", func(issue string) (map[string]any, error) {
			return map[string]any{"id": issue, "body": in.Body.Body}, nil
		})
	}, func(op *huma.Operation) { op.OperationID = "v1-rework-issue" })
	huma.Post(api, "/api/v1/issues/{key}/answer", func(ctx context.Context, in *v1Text) (*v1Issue, error) {
		return review(ctx, in.Key, "run.answer", func(issue string) (map[string]any, error) {
			run, err := store.LatestRunID(ctx, issue)
			if err != nil {
				return nil, syncError(ctx, err)
			}
			if run == "" {
				return nil, huma.Error400BadRequest("issue has no run")
			}
			return map[string]any{"id": run, "body": in.Body.Body}, nil
		})
	}, func(op *huma.Operation) { op.OperationID = "v1-answer-issue" })
	huma.Post(api, "/api/v1/issues/{key}/comments", func(ctx context.Context, in *v1Update) (*v1Issue, error) {
		issueID, err := v1Lookup(ctx, store, mtsync.RefIssue, in.Key)
		if err != nil {
			return nil, err
		}
		if issueID == "" {
			return nil, huma.Error404NotFound("issue not found")
		}
		id, err := uuid.NewV7()
		if err != nil {
			return nil, syncError(ctx, err)
		}
		if len(in.Body) != 1 {
			return nil, huma.Error400BadRequest("comment requires only body")
		}
		args := map[string]any{"id": id.String(), "issue_id": issueID, "body": in.Body["body"]}
		if err = v1Apply(ctx, store, "comment.create", args); err != nil {
			return nil, err
		}
		return &v1Issue{Body: args}, nil
	}, func(op *huma.Operation) { op.OperationID = "v1-create-comment" })
}
