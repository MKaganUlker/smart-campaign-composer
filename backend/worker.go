package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Worker sends queued messages. The queue is the messages table:
//
//	queued --claim--> sending --provider OK--> sent
//	                     |----retryable error--> queued (next_attempt_at later)
//	                     |----permanent error / too many attempts--> failed
//	                     '----consent withdrawn--> skipped
//
// A claim is a lease (locked_until). If a worker dies mid-send, the lease
// expires and another worker sends the message again. That is safe because
// every message has a fixed idempotency key and the provider deduplicates by
// it; the same key is also what makes "accepted but the connection dropped"
// harmless. Delivery is at-least-once to the provider, exactly-once to the
// recipient.
type Worker struct {
	db          *pgxpool.Pool
	providerURL string
	client      *http.Client
	limiter     *rateLimiter

	Concurrency int           // senders per channel in this process
	Lease       time.Duration // how long a claim is valid
	Idle        time.Duration // sleep when the queue is empty
	BackoffBase time.Duration // first retry delay, doubled each attempt
	MaxBackoff  time.Duration
	MaxAttempts int
}

func newWorker(db *pgxpool.Pool, providerURL string, perSecond int) *Worker {
	return &Worker{
		db:          db,
		providerURL: providerURL,
		client:      &http.Client{Timeout: 5 * time.Second},
		limiter:     newRateLimiter(db, perSecond),
		Concurrency: 10,
		Lease:       30 * time.Second,
		Idle:        500 * time.Millisecond,
		BackoffBase: time.Second,
		MaxBackoff:  time.Minute,
		MaxAttempts: 8,
	}
}

func runWorker(ctx context.Context) {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	db, err := connectDB(ctx, env("DATABASE_URL", "postgres://scc:scc@localhost:5432/scc"), 0)
	if err != nil {
		log.Fatal(err)
	}
	w := newWorker(db, env("PROVIDER_URL", "http://localhost:8081"), envInt("RATE_LIMIT_PER_SEC", 100))
	w.Concurrency = envInt("WORKER_CONCURRENCY", 10)
	log.Printf("worker started: %d senders per channel, %d msg/s per channel shared by all workers",
		w.Concurrency, envInt("RATE_LIMIT_PER_SEC", 100))
	w.Run(ctx)
}

// Run processes both channels until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, ch := range []string{"sms", "email"} {
		for i := 0; i < w.Concurrency; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for ctx.Err() == nil {
					done, err := w.processOne(ctx, ch)
					if err != nil && ctx.Err() == nil {
						log.Printf("worker %s: %v", ch, err)
					}
					if !done {
						sleep(ctx, w.Idle)
					}
				}
			}()
		}
	}
	wg.Wait()
}

type claimed struct {
	ID, CampaignID, UserID int64
	Channel                string
	Attempt                int // attempts so far, including this one; the fencing token
	Tries                  int // attempts since approval or the last manual resend
}

// idempotencyKey is the same for every attempt of a message, by any worker.
func (m claimed) idempotencyKey() string {
	return fmt.Sprintf("campaign-%d-user-%d-%s", m.CampaignID, m.UserID, m.Channel)
}

// claim takes one due message (or one whose lease expired) for this channel.
// SKIP LOCKED lets many workers claim different rows without waiting.
// Taking over an expired lease means the previous worker died somewhere in
// deliver(), possibly after the provider accepted the message, so the row is
// marked maybe_delivered ("status" in SET is the old value).
func (w *Worker) claim(ctx context.Context, channel string) (claimed, bool, error) {
	m := claimed{Channel: channel}
	err := w.db.QueryRow(ctx, `
		UPDATE messages SET status = 'sending', attempts = attempts + 1,
			locked_until = now() + make_interval(secs => $2),
			maybe_delivered = maybe_delivered OR status = 'sending'
		WHERE id = (
			SELECT id FROM messages
			WHERE channel = $1 AND (
				(status = 'queued' AND next_attempt_at <= now()) OR
				(status = 'sending' AND locked_until < now()))
			ORDER BY next_attempt_at, id
			LIMIT 1
			FOR UPDATE SKIP LOCKED)
		RETURNING id, campaign_id, user_id, attempts, attempts - retry_from`,
		channel, w.Lease.Seconds()).Scan(&m.ID, &m.CampaignID, &m.UserID, &m.Attempt, &m.Tries)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

// processOne claims and handles one message. It reports whether there was a
// message to process.
func (w *Worker) processOne(ctx context.Context, channel string) (bool, error) {
	m, ok, err := w.claim(ctx, channel)
	if err != nil || !ok {
		return false, err
	}
	res := w.deliver(ctx, m)
	return true, w.record(ctx, m, res)
}

type sendResult struct {
	ok         bool
	skipped    bool // consent withdrawn
	permanent  bool // retrying cannot help
	providerID string
	retryAfter *time.Duration // from a 429 Retry-After header; nil = use backoff
	uncertain  bool           // sent, but no answer: the provider may have accepted it
	err        string
}

// deliver waits for a rate-limit slot, re-reads consent and content, and
// calls the provider.
func (w *Worker) deliver(ctx context.Context, m claimed) sendResult {
	if err := w.limiter.wait(ctx, m.Channel); err != nil {
		return sendResult{err: "rate limiter: " + err.Error()}
	}

	// Read consent right before the HTTP call, after any rate-limit wait, so
	// a withdrawal after approval (or between retries) is respected.
	var consent bool
	var first, last, city, phone, email, smsText, subject, body string
	err := w.db.QueryRow(ctx, `
		SELECT CASE WHEN $2 = 'sms' THEN u.sms_opt_in ELSE u.email_opt_in END,
			u.first_name, u.last_name, u.city, u.phone, u.email, c.sms_text, c.email_subject, c.email_body
		FROM messages m JOIN users u ON u.id = m.user_id JOIN campaigns c ON c.id = m.campaign_id
		WHERE m.id = $1`, m.ID, m.Channel).Scan(&consent, &first, &last, &city, &phone, &email, &smsText, &subject, &body)
	if err != nil {
		return sendResult{err: "load message: " + err.Error()}
	}
	if !consent {
		return sendResult{skipped: true, err: "consent withdrawn"}
	}

	values := map[string]string{"first_name": first, "last_name": last, "city": city}
	payload := map[string]string{"channel": m.Channel}
	if m.Channel == "sms" {
		payload["to"], payload["body"] = phone, render(smsText, values)
		// Approval already checked the worst case; this guards the real text.
		if n := utf8.RuneCountInString(payload["body"]); n > maxSMS {
			return sendResult{permanent: true, err: fmt.Sprintf("sms is %d characters", n)}
		}
	} else {
		payload["to"], payload["subject"], payload["body"] = email, render(subject, values), render(body, values)
		if n := utf8.RuneCountInString(payload["subject"]); n > maxEmailSubject {
			return sendResult{permanent: true, err: fmt.Sprintf("subject is %d characters", n)}
		}
	}
	return w.post(ctx, m.idempotencyKey(), payload)
}

func (w *Worker) post(ctx context.Context, key string, payload map[string]string) sendResult {
	b, _ := json.Marshal(payload)
	// io.NopCloser hides the body type, so the request has no GetBody. Without
	// that, net/http treats a request with an Idempotency-Key header as
	// replayable and silently re-sends it when a reused connection drops,
	// which would bypass the rate limiter. Every retry must go through record().
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.providerURL+"/send", io.NopCloser(bytes.NewReader(b)))
	if err != nil {
		return sendResult{permanent: true, err: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	resp, err := w.client.Do(req)
	if err != nil {
		// Timeout or dropped connection: the provider may or may not have
		// accepted the message. Retrying with the same key is safe. Only a
		// failed dial (connection refused, unknown host) means the request
		// certainly never arrived.
		var op *net.OpError
		dialFailed := errors.As(err, &op) && op.Op == "dial"
		return sendResult{err: err.Error(), uncertain: !dialFailed}
	}
	defer resp.Body.Close()
	var out struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted:
		return sendResult{ok: true, providerID: out.ID}
	case resp.StatusCode == http.StatusTooManyRequests:
		res := sendResult{err: "429 " + out.Error}
		if d, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
			res.retryAfter = &d
		}
		return res
	case resp.StatusCode >= 500:
		return sendResult{err: fmt.Sprintf("%d %s", resp.StatusCode, out.Error)}
	default:
		return sendResult{permanent: true, err: fmt.Sprintf("%d %s", resp.StatusCode, out.Error)}
	}
}

// record stores the outcome. "AND attempts = $2" fences out a worker whose
// lease expired and whose message was meanwhile claimed by someone else.
// maybe_delivered is sticky: once an attempt may have reached the provider,
// a later "failed" or "skipped" is shown as "maybe delivered".
func (w *Worker) record(ctx context.Context, m claimed, res sendResult) error {
	var err error
	switch {
	case res.ok:
		_, err = w.db.Exec(ctx, `UPDATE messages SET status = 'sent', sent_at = now(), provider_id = $3,
			locked_until = NULL, last_error = '' WHERE id = $1 AND attempts = $2`, m.ID, m.Attempt, res.providerID)
	case res.skipped:
		_, err = w.db.Exec(ctx, `UPDATE messages SET status = 'skipped', locked_until = NULL, last_error = $3
			WHERE id = $1 AND attempts = $2`, m.ID, m.Attempt, res.err)
	case res.permanent || m.Tries >= w.MaxAttempts:
		_, err = w.db.Exec(ctx, `UPDATE messages SET status = 'failed', locked_until = NULL, last_error = $3,
			maybe_delivered = maybe_delivered OR $4 WHERE id = $1 AND attempts = $2`, m.ID, m.Attempt, res.err, res.uncertain)
	default:
		delay := w.backoff(m.Tries)
		if res.retryAfter != nil {
			delay = *res.retryAfter
		}
		_, err = w.db.Exec(ctx, `UPDATE messages SET status = 'queued', locked_until = NULL, last_error = $3,
			next_attempt_at = now() + make_interval(secs => $4), maybe_delivered = maybe_delivered OR $5
			WHERE id = $1 AND attempts = $2`, m.ID, m.Attempt, res.err, delay.Seconds(), res.uncertain)
	}
	return err
}

// backoff: exponential with ±20% jitter so retries do not arrive in waves.
func (w *Worker) backoff(attempt int) time.Duration {
	d := w.BackoffBase << min(attempt-1, 16)
	if d > w.MaxBackoff || d <= 0 {
		d = w.MaxBackoff
	}
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
}

// parseRetryAfter accepts both forms from RFC 9110: delay in seconds ("120")
// or an HTTP-date ("Wed, 21 Oct 2026 07:28:00 GMT"). A date in the past means
// "retry now". ok is false if the header is missing or invalid.
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	t, err := http.ParseTime(v)
	if err != nil {
		return 0, false
	}
	return max(t.Sub(now), 0), true
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
