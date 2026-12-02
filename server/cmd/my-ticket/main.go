package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"my-ticket/server/internal/api"
	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
	"my-ticket/server/web"
)

func main() {
	openAPI := flag.Bool("openapi", false, "write the OpenAPI schema to stdout")
	flag.Parse()

	if err := run(context.Background(), *openAPI); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, openAPI bool) error {
	if openAPI {
		_, schema := newRouter(nil, nil)
		if err := json.NewEncoder(os.Stdout).Encode(schema.OpenAPI()); err != nil {
			return fmt.Errorf("write OpenAPI schema: %w", err)
		}
		return nil
	}

	dataDir := os.Getenv("MT_DATA_DIR")
	if dataDir == "" {
		dataDir = "data"
	}
	conn, err := db.Open(ctx, filepath.Join(dataDir, "my-ticket.db"))
	if err != nil {
		return fmt.Errorf("initialize database: %w", err)
	}
	defer conn.Close()

	authenticator, err := auth.New(conn, os.Getenv("MT_PASSWORD_HASH"), os.Getenv("MT_SESSION_KEY"))
	if err != nil {
		return fmt.Errorf("initialize authentication: %w", err)
	}
	store := mtsync.New(conn)
	if err := mutate.New(store).ResumeQueue(ctx); err != nil {
		return fmt.Errorf("resume run queue: %w", err)
	}
	router, _ := newRouter(conn, authenticator)
	spa, err := web.Handler()
	if err != nil {
		return err
	}
	router.NotFound(spa.ServeHTTP)

	addr := os.Getenv("MT_ADDR")
	if addr == "" {
		port := os.Getenv("PORT")
		if port == "" {
			port = "8080"
		}
		addr = net.JoinHostPort("", port)
	}
	server := &http.Server{
		Addr:              addr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("Listening on %s", addr)
	if err := server.ListenAndServe(); err != nil {
		return fmt.Errorf("serve HTTP: %w", err)
	}
	return nil
}

func newRouter(conn *sql.DB, authenticator *auth.Auth) (*chi.Mux, huma.API) {
	router := chi.NewRouter()
	if authenticator != nil {
		router.Use(authenticator.Middleware)
		router.HandleFunc("/api/login", authenticator.Login)
		router.HandleFunc("/api/tokens", authenticator.Tokens)
		router.HandleFunc("/api/tokens/*", authenticator.Tokens)
	}
	schema := api.Register(router)
	store := mtsync.New(conn)
	api.RegisterSync(router, schema, store)
	api.RegisterV1(schema, store)
	return router, schema
}
