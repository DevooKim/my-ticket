package api

import (
	"net/http"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/mutate"
)

// asFirstAccount stands in for the auth middleware: every request is the
// first account's person.
func asFirstAccount(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(auth.WithIdentity(r.Context(), mutate.SeedActorID, mutate.SeedActorID)))
	})
}
