package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	var lastBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "GET" {
			data, _ := io.ReadAll(r.Body)
			lastBody = string(data)
		}
		switch r.URL.Path {
		case "/api/v1/issues":
			if r.Method == "GET" {
				fmt.Fprint(w, `[{"key":"TEST-1","title":"Example","status":"todo"}]`)
			} else {
				fmt.Fprint(w, `{"key":"TEST-1","title":"Example","status":"todo"}`)
			}
		case "/api/v1/issues/TEST-1":
			fmt.Fprint(w, `{"key":"TEST-1","title":"Example","status":"todo","description":"Details","comments":[{"body":"Hello"}],"children":[],"relations":[]}`)
		case "/api/v1/issues/TEST-1/comments":
			fmt.Fprint(w, `{"body":"Hello"}`)
		case "/api/sync/bootstrap":
			fmt.Fprint(w, `{"rows":{"bots":[{"actor_id":"a","ade":"claude","role":"worker","scope":"commit","deleted_at":null}],"actors":[{"id":"a","name":"bot","deleted_at":null}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var out, errout bytes.Buffer
	c := &cli{in: strings.NewReader(""), out: &out, errout: &errout, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.toml")}
	ctx := context.Background()
	if err := c.run(ctx, []string{"login", "--url", server.URL, "--token", "test-token"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(c.configPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("config permissions: %v %v", info, err)
	}
	tests := []struct {
		name string
		args []string
		want string
	}{{"list", []string{"issue", "list", "--project", "TEST"}, "TEST-1"}, {"show", []string{"issue", "show", "TEST-1"}, "Details"}, {"create", []string{"issue", "create", "--project", "TEST", "--title", "Example"}, "TEST-1"}, {"update", []string{"issue", "update", "TEST-1", "--status", "todo"}, "TEST-1"}, {"comment", []string{"comment", "TEST-1", "Hello"}, "Hello"}, {"bots", []string{"bot", "list"}, "bot"}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out.Reset()
			if err := c.run(ctx, tt.args); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tt.want) {
				t.Fatal(out.String())
			}
			out.Reset()
			if err := c.run(ctx, append(tt.args, "--json")); err != nil {
				t.Fatal(err)
			}
			if !json.Valid(out.Bytes()) {
				t.Fatal(out.String())
			}
		})
	}
	for _, args := range [][]string{
		{"issue", "create", "--project", "TEST", "--title", "Next", "--blocked-by", "TEST-1, TEST-2"},
		{"issue", "update", "TEST-1", "--blocked-by", "TEST-2"},
	} {
		if err := c.run(ctx, args); err != nil {
			t.Fatal(err)
		}
		var body struct {
			BlockedBy []string `json:"blocked_by"`
		}
		if err := json.Unmarshal([]byte(lastBody), &body); err != nil || len(body.BlockedBy) == 0 || body.BlockedBy[len(body.BlockedBy)-1] != "TEST-2" {
			t.Fatalf("%v sent %s", args, lastBody)
		}
	}
	// The description travels with the create so the bot sees it from its first message.
	if err := c.run(ctx, []string{"issue", "create", "--project", "TEST", "--title", "Next", "--desc", "Steps\nto repeat"}); err != nil {
		t.Fatal(err)
	}
	var created struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal([]byte(lastBody), &created); err != nil || created.Description != "Steps\nto repeat" {
		t.Fatalf("create sent %s", lastBody)
	}
	if err := c.run(ctx, []string{"issue", "update", "TEST-1", "--blocked-by", " , "}); err == nil {
		t.Fatal("empty blocked-by keys must be rejected")
	}
	if err := c.save(config{URL: server.URL, Token: "wrong"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"issue", "list"}); err == nil || !strings.Contains(err.Error(), "mt login") {
		t.Fatalf("authentication: %v", err)
	}
}
func TestPasswordLogin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/login":
			http.SetCookie(w, &http.Cookie{Name: "mt_session", Value: "session", Secure: true})
			w.WriteHeader(204)
		case "/api/sync/bootstrap":
			if _, err := r.Cookie("mt_session"); err != nil {
				t.Error(err)
			}
			fmt.Fprint(w, `{"rows":{"actors":[{"id":"human","kind":"human","deleted_at":null}]}}`)
		case "/api/tokens":
			fmt.Fprint(w, `{"token":"issued-token"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var out bytes.Buffer
	path := filepath.Join(t.TempDir(), "config.toml")
	c := &cli{in: strings.NewReader(server.URL + "\npassword\n"), out: &out, errout: &out, client: server.Client(), configPath: path}
	if err := c.run(context.Background(), []string{"login"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "password") || !strings.Contains(string(b), "issued-token") {
		t.Fatal("password stored or token missing")
	}
}
