package main

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgreSQL holds everything: users, campaigns, the message queue and the
// shared rate limiter state. There is no separate queue service.
const schema = `
CREATE TABLE IF NOT EXISTS users (
	id               BIGSERIAL PRIMARY KEY,
	first_name       TEXT NOT NULL,
	last_name        TEXT NOT NULL,
	email            TEXT NOT NULL,
	phone            TEXT NOT NULL,
	city             TEXT NOT NULL,
	sms_opt_in       BOOLEAN NOT NULL,
	email_opt_in     BOOLEAN NOT NULL,
	last_cart_add_at TIMESTAMPTZ,
	last_purchase_at TIMESTAMPTZ,
	total_orders     INT NOT NULL DEFAULT 0,
	total_spent      NUMERIC(12,2) NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS campaigns (
	id            BIGSERIAL PRIMARY KEY,
	brief         TEXT NOT NULL,
	rule          JSONB NOT NULL,
	summary       TEXT NOT NULL DEFAULT '',
	status        TEXT NOT NULL DEFAULT 'draft', -- draft | approved
	sms_text      TEXT NOT NULL DEFAULT '',
	email_subject TEXT NOT NULL DEFAULT '',
	email_body    TEXT NOT NULL DEFAULT '',
	created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
	approved_at   TIMESTAMPTZ
);

-- One row per (campaign, user, channel). The UNIQUE constraint is what makes
-- "the same message never goes to the same person twice" hold even if
-- approval runs twice.
CREATE TABLE IF NOT EXISTS messages (
	id              BIGSERIAL PRIMARY KEY,
	campaign_id     BIGINT NOT NULL REFERENCES campaigns(id),
	user_id         BIGINT NOT NULL REFERENCES users(id),
	channel         TEXT NOT NULL CHECK (channel IN ('sms', 'email')),
	status          TEXT NOT NULL DEFAULT 'queued', -- queued | sending | sent | failed | skipped
	attempts        INT NOT NULL DEFAULT 0,
	next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	locked_until    TIMESTAMPTZ,
	last_error      TEXT NOT NULL DEFAULT '',
	provider_id     TEXT NOT NULL DEFAULT '',
	sent_at         TIMESTAMPTZ,
	UNIQUE (campaign_id, user_id, channel)
);
-- Columns added after the first release: ADD COLUMN IF NOT EXISTS keeps an
-- existing database volume working.
-- maybe_delivered: some attempt timed out or lost the connection after the
-- request was sent, so the provider may have accepted it.
ALTER TABLE messages ADD COLUMN IF NOT EXISTS maybe_delivered BOOLEAN NOT NULL DEFAULT false;
-- retry_from: value of attempts when failed messages were last put back in
-- the queue by hand; the attempt limit counts from here. attempts itself
-- keeps growing because it is also the fencing token (see worker.record).
ALTER TABLE messages ADD COLUMN IF NOT EXISTS retry_from INT NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS messages_pending ON messages (channel, next_attempt_at)
	WHERE status IN ('queued', 'sending');

-- Shared rate limiter: the next free send slot per channel (see ratelimit.go).
CREATE TABLE IF NOT EXISTS rate_limits (
	channel   TEXT PRIMARY KEY,
	next_slot TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO rate_limits (channel) VALUES ('sms'), ('email') ON CONFLICT DO NOTHING;
`

// connectDB opens a pool, waits for the database, creates the schema and
// seeds users if the table is empty. Safe to call from several processes at
// once thanks to the advisory lock.
func connectDB(ctx context.Context, url string, seedUsers int) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	// Every process has its own pool. pgx defaults to one connection per CPU,
	// so a few workers on a large host would use up PostgreSQL's 100
	// connections. 8 is plenty: a sender holds a connection only for one
	// short query at a time. api + 10 workers = 88 connections at most.
	cfg.MaxConns = int32(envInt("DB_MAX_CONNS", 8))
	var pool *pgxpool.Pool
	for i := 0; i < 30; i++ {
		pool, err = pgxpool.NewWithConfig(ctx, cfg)
		if err == nil {
			if err = pool.Ping(ctx); err == nil {
				break
			}
			pool.Close()
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(4242)"); err != nil {
		return nil, err
	}
	defer conn.Exec(ctx, "SELECT pg_advisory_unlock(4242)")

	if _, err := conn.Exec(ctx, schema); err != nil {
		return nil, fmt.Errorf("create schema: %w", err)
	}
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM users").Scan(&count); err != nil {
		return nil, err
	}
	if count == 0 && seedUsers > 0 {
		if err := seed(ctx, conn.Conn(), seedUsers); err != nil {
			return nil, fmt.Errorf("seed: %w", err)
		}
	}
	return pool, nil
}

// Cities known to the system. The segment validator only accepts these, so a
// typo or an invented city is an error instead of a silent empty audience.
var cities = []string{"İstanbul", "Ankara", "İzmir", "Bursa", "Antalya", "Adana", "Konya", "Gaziantep", "Kocaeli", "Eskişehir"}

var firstNames = []string{"Ayşe", "Fatma", "Zeynep", "Elif", "Merve", "Selin", "Ece", "Deniz", "Mehmet", "Ahmet",
	"Mustafa", "Emre", "Burak", "Can", "Kerem", "Hakan", "Ömer", "Gülşen", "İrem", "Şule", "Oğuz", "Barış",
	"Cem", "Yağmur", "Aleyna", "Abdurrahman", "Ayşegül Nur", "Gizem", "Tuğba", "Serkan"}

var lastNames = []string{"Yılmaz", "Kaya", "Demir", "Şahin", "Çelik", "Yıldız", "Aydın", "Öztürk", "Arslan", "Doğan",
	"Kılıç", "Aslan", "Çetin", "Kara", "Koç", "Kurt", "Özdemir", "Polat", "Erdoğan", "Güneş"}

// seed inserts n deterministic fake users (same data on every fresh start).
func seed(ctx context.Context, conn *pgx.Conn, n int) error {
	r := rand.New(rand.NewSource(42))
	now := time.Now()
	daysAgo := func(maxDays int) any {
		return now.Add(-time.Duration(r.Intn(maxDays*24)) * time.Hour)
	}
	rows := make([][]any, 0, n)
	for i := 1; i <= n; i++ {
		first := firstNames[r.Intn(len(firstNames))]
		last := lastNames[r.Intn(len(lastNames))]
		var cart, purchase any
		if r.Float64() < 0.6 {
			cart = daysAgo(90)
		}
		orders := 0
		spent := 0.0
		if r.Float64() < 0.7 {
			purchase = daysAgo(180)
			orders = 1 + r.Intn(20)
			spent = float64(orders) * (50 + r.Float64()*450)
		}
		rows = append(rows, []any{
			first, last,
			fmt.Sprintf("%s.%s%d@example.test", strings.ReplaceAll(asciiLower(first), " ", ""), asciiLower(last), i),
			fmt.Sprintf("+90555%07d", i),
			cities[r.Intn(len(cities))],
			r.Float64() < 0.7, // sms opt-in
			r.Float64() < 0.8, // email opt-in
			cart, purchase, orders, fmt.Sprintf("%.2f", spent),
		})
	}
	_, err := conn.CopyFrom(ctx, pgx.Identifier{"users"},
		[]string{"first_name", "last_name", "email", "phone", "city", "sms_opt_in", "email_opt_in",
			"last_cart_add_at", "last_purchase_at", "total_orders", "total_spent"},
		pgx.CopyFromRows(rows))
	return err
}

func asciiLower(s string) string {
	s = strings.NewReplacer("ı", "i", "İ", "i", "ş", "s", "Ş", "s", "ğ", "g", "Ğ", "g", "ü", "u", "Ü", "u",
		"ö", "o", "Ö", "o", "ç", "c", "Ç", "c", "â", "a").Replace(s)
	return strings.ToLower(s)
}
