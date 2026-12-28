package main

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// testDB connects to the test database (TEST_DATABASE_URL) and empties the
// campaign/message tables. Tests that need it are skipped without a database.
func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := connectDB(ctx, url, 2000)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	_, err = db.Exec(ctx, `TRUNCATE messages, campaigns RESTART IDENTITY;
		UPDATE rate_limits SET next_slot = now();
		UPDATE users SET sms_opt_in = (id % 10 < 7), email_opt_in = (id % 10 < 8)`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestSeedCreatesUsers(t *testing.T) {
	db := testDB(t)
	var n int
	if err := db.QueryRow(context.Background(), "SELECT count(*) FROM users").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n < 1000 {
		t.Fatalf("expected seeded users, got %d", n)
	}
}

// Each process (api, every worker) has its own pool. With the pgx default
// (one connection per CPU) ten workers on a 12-CPU host exceed PostgreSQL's
// 100 connections; a fixed cap keeps adding workers safe.
func TestConnectionPoolIsCapped(t *testing.T) {
	db := testDB(t)
	if got := db.Config().MaxConns; got != 8 {
		t.Fatalf("MaxConns = %d, want 8 (DB_MAX_CONNS default)", got)
	}
}
