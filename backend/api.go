package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type server struct {
	db *pgxpool.Pool
}

func runAPI(ctx context.Context) {
	db, err := connectDB(ctx, env("DATABASE_URL", "postgres://scc:scc@localhost:5432/scc"), envInt("SEED_USERS", 5000))
	if err != nil {
		log.Fatal(err)
	}
	s := &server{db: db}
	addr := ":" + env("PORT", "8080")
	log.Printf("api listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, s.routes(env("WEB_DIR", "./web"))))
}

func (s *server) routes(webDir string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	if _, err := os.Stat(webDir); err == nil {
		mux.Handle("/", http.FileServer(http.Dir(webDir)))
	}
	return mux
}

// health reports whether the API can reach the database.
func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.db.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "down", "database": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "database": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
