package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"

	"my-ticket/server/internal/api"
	"my-ticket/server/web"
)

func main() {
	openAPI := flag.Bool("openapi", false, "write the OpenAPI schema to stdout")
	flag.Parse()

	if err := run(*openAPI); err != nil {
		log.Fatal(err)
	}
}

func run(openAPI bool) error {
	router := chi.NewRouter()
	api := api.Register(router)
	if openAPI {
		if err := json.NewEncoder(os.Stdout).Encode(api.OpenAPI()); err != nil {
			return fmt.Errorf("write OpenAPI schema: %w", err)
		}
		return nil
	}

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
