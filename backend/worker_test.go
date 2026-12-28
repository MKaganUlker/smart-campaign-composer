package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// startProvider runs the mock provider in-process so tests can count what it
// received.
func startProvider(t *testing.T, p *Provider) string {
	srv := httptest.NewServer(p.Handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

func testWorker(db *pgxpool.Pool, url string) *Worker {
	w := newWorker(db, url, 100)
	w.Concurrency = 10
	w.Idle = 20 * time.Millisecond
	w.BackoffBase = 50 * time.Millisecond
	return w
}

// enqueue creates an approved campaign with one SMS and one email for each
// of the first n users (all given consent).
func enqueue(t *testing.T, db *pgxpool.Pool, n int) int64 {
	ctx := context.Background()
	var id int64
	err := db.QueryRow(ctx, `INSERT INTO campaigns (brief, rule, status, sms_text, email_subject, email_body, approved_at)
		VALUES ('test', '{"conditions":[]}', 'approved', 'Merhaba {{first_name}}', 'Konu {{first_name}}', 'Gövde', now())
		RETURNING id`).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `UPDATE users SET sms_opt_in = true, email_opt_in = true WHERE id <= $1;
		`, n)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO messages (campaign_id, user_id, channel)
		SELECT $1, id, ch FROM users, unnest(ARRAY['sms', 'email']) ch WHERE id <= $2`, id, n)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// runUntilDone runs the workers until no message of the campaign is pending.
func runUntilDone(t *testing.T, db *pgxpool.Pool, campaign int64, timeout time.Duration, workers ...*Worker) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func() { defer wg.Done(); w.Run(ctx) }()
	}
	defer func() { cancel(); wg.Wait() }()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var pending int
		db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE campaign_id = $1 AND status IN ('queued', 'sending')`,
			campaign).Scan(&pending)
		if pending == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("messages still pending after %s", timeout)
}

func statusCounts(t *testing.T, db *pgxpool.Pool, campaign int64) map[string]int {
	rows, err := db.Query(context.Background(), `SELECT status, count(*) FROM messages WHERE campaign_id = $1 GROUP BY status`, campaign)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var s string
		var n int
		rows.Scan(&s, &n)
		out[s] = n
	}
	return out
}

// assertEachRecipientOnce checks on the provider side that nobody got the
// same campaign message twice on a channel.
func assertEachRecipientOnce(t *testing.T, p *Provider) {
	t.Helper()
	seen := map[string]bool{}
	for _, d := range p.Deliveries() {
		k := d.Channel + "/" + d.To
		if seen[k] {
			t.Fatalf("duplicate delivery to %s", k)
		}
		seen[k] = true
	}
}

func TestRateLimitIsSharedAcrossWorkers(t *testing.T) {
	db := testDB(t)
	p := NewProvider(1)
	url := startProvider(t, p)
	campaign := enqueue(t, db, 300) // 300 SMS + 300 email

	start := time.Now()
	// Three independent workers, as if they were three processes. They share
	// nothing but the database.
	runUntilDone(t, db, campaign, 30*time.Second, testWorker(db, url), testWorker(db, url), testWorker(db, url))
	elapsed := time.Since(start)

	stats := p.Stats()
	for _, ch := range []string{"sms", "email"} {
		if got := stats.MaxPerSecond[ch]; got > 100 {
			t.Errorf("%s: %d requests within one second, limit is 100", ch, got)
		}
		if got := stats.MaxPerSecond[ch]; got < 80 {
			t.Errorf("%s: only %d requests per second; workers should get close to the limit", ch, got)
		}
	}
	// 300 messages per channel at 100/s cannot finish in under ~3 seconds.
	if elapsed < 2900*time.Millisecond {
		t.Errorf("finished in %s; three workers must not each get their own 100/s", elapsed)
	}
	if stats.Delivered != 600 || statusCounts(t, db, campaign)["sent"] != 600 {
		t.Fatalf("delivered=%d statuses=%v", stats.Delivered, statusCounts(t, db, campaign))
	}
	t.Logf("elapsed=%s max/s=%v", elapsed, stats.MaxPerSecond)
}

func TestConsentIsCheckedAgainRightBeforeEachSend(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	campaign := enqueue(t, db, 20)
	// User 1 withdraws SMS consent after approval, before the worker runs.
	db.Exec(ctx, `UPDATE users SET sms_opt_in = false WHERE id = 1`)

	// User 2 withdraws consent while the first attempt is failing: the retry
	// must not send.
	p := NewProvider(1)
	p.Script = func(key string, attempt int) Fault {
		if strings.Contains(key, "-user-2-sms") && attempt == 1 {
			db.Exec(ctx, `UPDATE users SET sms_opt_in = false WHERE id = 2`)
			return Fault{Status: 500}
		}
		return Fault{}
	}
	runUntilDone(t, db, campaign, 20*time.Second, testWorker(db, startProvider(t, p)))

	var phone1, phone2 string
	db.QueryRow(ctx, `SELECT (SELECT phone FROM users WHERE id = 1), (SELECT phone FROM users WHERE id = 2)`).Scan(&phone1, &phone2)
	for _, d := range p.Deliveries() {
		if d.Channel == "sms" && (d.To == phone1 || d.To == phone2) {
			t.Fatalf("SMS delivered to %s after consent was withdrawn", d.To)
		}
	}
	if got := statusCounts(t, db, campaign); got["skipped"] != 2 || got["sent"] != 38 {
		t.Fatalf("expected 2 skipped and 38 sent, got %v", got)
	}
}

func TestAcceptedButConnectionDroppedIsNotSentTwice(t *testing.T) {
	db := testDB(t)
	campaign := enqueue(t, db, 25)
	p := NewProvider(1)
	// Every message is accepted on the first attempt but the response is lost.
	p.Script = func(key string, attempt int) Fault { return Fault{Drop: attempt == 1} }
	runUntilDone(t, db, campaign, 20*time.Second, testWorker(db, startProvider(t, p)))

	assertEachRecipientOnce(t, p)
	stats := p.Stats()
	if stats.Delivered != 50 || stats.DuplicateRequests != 50 {
		t.Fatalf("expected 50 deliveries and 50 deduplicated retries, got %+v", stats)
	}
	if got := statusCounts(t, db, campaign); got["sent"] != 50 {
		t.Fatalf("statuses %v", got)
	}
}

func TestWorkerCrashAfterSendIsNotSentTwice(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	campaign := enqueue(t, db, 1)
	p := NewProvider(1)
	url := startProvider(t, p)

	// Worker A claims the SMS, sends it, and "crashes" before recording the
	// result: the row stays in 'sending' with a lease.
	a := testWorker(db, url)
	a.Lease = 500 * time.Millisecond
	m, ok, err := a.claim(ctx, "sms")
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if res := a.deliver(ctx, m); !res.ok {
		t.Fatalf("first send failed: %+v", res)
	}

	// Worker B picks the message up once the lease has expired.
	time.Sleep(600 * time.Millisecond)
	runUntilDone(t, db, campaign, 10*time.Second, testWorker(db, url))

	assertEachRecipientOnce(t, p)
	stats := p.Stats()
	if stats.Requests["sms"] != 2 || stats.DuplicateRequests != 1 || stats.Delivered != 2 {
		t.Fatalf("expected the SMS to be re-sent once and deduplicated, got %+v", stats)
	}
	if got := statusCounts(t, db, campaign); got["sent"] != 2 {
		t.Fatalf("statuses %v", got)
	}
}

func TestRetryAfterIsHonouredInBothFormats(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	campaign := enqueue(t, db, 1) // one SMS, one email
	p := NewProvider(1)
	p.Script = func(key string, attempt int) Fault {
		if attempt > 1 {
			return Fault{}
		}
		if strings.HasSuffix(key, "-sms") {
			return Fault{Status: 429, RetryAfter: "4"}
		}
		return Fault{Status: 429, RetryAfter: time.Now().Add(6 * time.Second).UTC().Format(http.TimeFormat)}
	}
	w := testWorker(db, startProvider(t, p))
	for _, ch := range []string{"sms", "email"} {
		if done, err := w.processOne(ctx, ch); !done || err != nil {
			t.Fatalf("%s: done=%v err=%v", ch, done, err)
		}
	}
	wait := map[string]float64{}
	rows, _ := db.Query(ctx, `SELECT channel, extract(epoch FROM next_attempt_at - now())::float8 FROM messages WHERE campaign_id = $1`, campaign)
	for rows.Next() {
		var ch string
		var secs float64
		rows.Scan(&ch, &secs)
		wait[ch] = secs
	}
	rows.Close()
	// HTTP-date has one-second precision, so allow a second of slack.
	if wait["sms"] < 3.5 || wait["sms"] > 4.5 {
		t.Errorf("Retry-After: 4 should delay ~4s, got %.2fs", wait["sms"])
	}
	if wait["email"] < 4.5 || wait["email"] > 6.5 {
		t.Errorf("Retry-After HTTP-date 6s ahead should delay ~6s, got %.2fs", wait["email"])
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		in   string
		want time.Duration
		ok   bool
	}{
		{"120", 120 * time.Second, true},
		{" 3 ", 3 * time.Second, true},
		{"Mon, 28 Dec 2026 12:00:30 GMT", 30 * time.Second, true},
		{"Mon, 28 Dec 2026 11:00:00 GMT", 0, true}, // in the past: retry now
		{"-1", 0, false},
		{"soon", 0, false},
		{"", 0, false},
	}
	for _, c := range cases {
		got, ok := parseRetryAfter(c.in, now)
		if got != c.want || ok != c.ok {
			t.Errorf("parseRetryAfter(%q) = %v, %v; want %v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestRandomFaultsStillDeliverEachMessageOnce(t *testing.T) {
	db := testDB(t)
	campaign := enqueue(t, db, 100)
	p := NewProvider(7)
	p.ErrorRate, p.RateLimitRate, p.DropRate, p.MaxDelay = 0.15, 0.10, 0.10, 20*time.Millisecond
	url := startProvider(t, p)
	runUntilDone(t, db, campaign, 60*time.Second, testWorker(db, url), testWorker(db, url))

	assertEachRecipientOnce(t, p)
	got := statusCounts(t, db, campaign)
	if got["sent"] != p.Stats().Delivered || got["sent"]+got["failed"] != 200 {
		t.Fatalf("statuses %v, provider %+v", got, p.Stats())
	}
	// Retries go through the same limiter as first attempts.
	for ch, n := range p.Stats().MaxPerSecond {
		if n > 100 {
			t.Errorf("%s: %d requests within one second", ch, n)
		}
	}
	t.Logf("statuses=%v provider=%+v", got, p.Stats())
}

func TestStatsAndMetricsReflectDelivery(t *testing.T) {
	s, h := testServer(t)
	id := createTestCampaign(t, h)
	doJSON(t, h, "POST", fmt.Sprintf("/api/campaigns/%d/approve", id), goodContent)
	p := NewProvider(1)
	runUntilDone(t, s.db, int64(id), 20*time.Second, testWorker(s.db, startProvider(t, p)))

	_, c := doJSON(t, h, "GET", fmt.Sprintf("/api/campaigns/%d", id), nil)
	sms := c["stats"].(map[string]any)["sms"].(map[string]any)
	if int(sms["sent"].(float64)) != int(c["audience"].(map[string]any)["sms"].(float64)) {
		t.Fatalf("stats %v audience %v", c["stats"], c["audience"])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	want := fmt.Sprintf(`scc_messages{channel="sms",status="sent"} %d`, int(sms["sent"].(float64)))
	if !strings.Contains(rec.Body.String(), want) || !strings.Contains(rec.Body.String(), "scc_llm_requests_total") {
		t.Fatalf("metrics missing %q:\n%s", want, rec.Body)
	}
}

// A message that ends as failed or skipped may still have reached the
// provider if any attempt timed out or lost the connection. It is counted
// separately so the dashboard does not call it plainly "failed".
func TestFailedAfterDroppedAttemptIsMarkedMaybeDelivered(t *testing.T) {
	s, h := testServer(t)
	ctx := context.Background()
	campaign := enqueue(t, s.db, 10)
	p := NewProvider(1)
	p.Script = func(key string, attempt int) Fault {
		var c, user int
		fmt.Sscanf(key, "campaign-%d-user-%d-", &c, &user)
		if user <= 5 && attempt == 1 {
			return Fault{Drop: true} // accepted, response lost
		}
		if user == 1 && strings.HasSuffix(key, "-email") {
			s.db.Exec(ctx, `UPDATE users SET email_opt_in = false WHERE id = 1`) // ends as skipped
		}
		return Fault{Status: 500}
	}
	w := testWorker(s.db, startProvider(t, p))
	w.MaxAttempts = 3
	runUntilDone(t, s.db, campaign, 20*time.Second, w)

	stats, err := campaignStats(ctx, s.db, campaign)
	if err != nil {
		t.Fatal(err)
	}
	// Users 1-5 on both channels were accepted once; 6-10 never were.
	if got := stats["sms"].MaybeDelivered + stats["email"].MaybeDelivered; got != 10 {
		t.Fatalf("maybe delivered = %d, want 10 (stats sms=%+v email=%+v)", got, *stats["sms"], *stats["email"])
	}
	if stats["sms"].Failed != 10 || stats["email"].Failed != 9 || stats["email"].Skipped != 1 {
		t.Fatalf("unexpected stats sms=%+v email=%+v", *stats["sms"], *stats["email"])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `scc_messages_maybe_delivered{channel="sms"} 5`) {
		t.Fatalf("metrics missing maybe_delivered:\n%s", rec.Body)
	}
}

// A refused connection means the request never left: not "maybe delivered".
func TestUnreachableProviderIsNotMaybeDelivered(t *testing.T) {
	db := testDB(t)
	campaign := enqueue(t, db, 3)
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	w := testWorker(db, url)
	w.MaxAttempts = 2
	runUntilDone(t, db, campaign, 20*time.Second, w)
	stats, err := campaignStats(context.Background(), db, campaign)
	if err != nil {
		t.Fatal(err)
	}
	if stats["sms"].Failed != 3 || stats["sms"].MaybeDelivered != 0 {
		t.Fatalf("got %+v", *stats["sms"])
	}
}

// After a long provider outage every message can end as failed. Resending
// puts only failed rows back in the queue; they keep their idempotency key,
// get a fresh attempt budget, and consent is read again before sending.
func TestRetryFailedRequeuesOnlyFailedMessages(t *testing.T) {
	s, h := testServer(t)
	ctx := context.Background()
	id := createTestCampaign(t, h)
	path := fmt.Sprintf("/api/campaigns/%d/retry-failed", id)
	if rec, _ := doJSON(t, h, "POST", path, nil); rec.Code != http.StatusConflict {
		t.Fatalf("retry on a draft: status %d, want 409", rec.Code)
	}
	doJSON(t, h, "POST", fmt.Sprintf("/api/campaigns/%d/approve", id), goodContent)

	outage := true
	var mu sync.Mutex
	p := NewProvider(1)
	p.Script = func(key string, attempt int) Fault {
		mu.Lock()
		defer mu.Unlock()
		if outage || attempt == 3 { // the first attempt after resending fails once more
			return Fault{Status: 500}
		}
		return Fault{}
	}
	url := startProvider(t, p)
	w := testWorker(s.db, url)
	w.MaxAttempts = 2
	runUntilDone(t, s.db, int64(id), 20*time.Second, w)
	before := statusCounts(t, s.db, int64(id))
	if before["failed"] == 0 || before["sent"] != 0 {
		t.Fatalf("expected everything failed, got %v", before)
	}

	// One recipient withdraws SMS consent during the outage.
	var withdrawn int64
	s.db.QueryRow(ctx, `SELECT min(user_id) FROM messages WHERE campaign_id = $1 AND channel = 'sms'`, id).Scan(&withdrawn)
	s.db.Exec(ctx, `UPDATE users SET sms_opt_in = false WHERE id = $1`, withdrawn)

	rec, out := doJSON(t, h, "POST", path, nil)
	if rec.Code != http.StatusOK || int(out["requeued"].(float64)) != before["failed"] {
		t.Fatalf("first retry: %d %s", rec.Code, rec.Body)
	}
	if _, out := doJSON(t, h, "POST", path, nil); int(out["requeued"].(float64)) != 0 {
		t.Fatalf("second click must not requeue again: %v", out)
	}

	mu.Lock()
	outage = false
	mu.Unlock()
	runUntilDone(t, s.db, int64(id), 20*time.Second, testWorker(s.db, url), w)
	after := statusCounts(t, s.db, int64(id))
	if after["sent"] != before["failed"]-1 || after["skipped"] != 1 || after["failed"] != 0 {
		t.Fatalf("after retry: %v (before %v)", after, before)
	}
	assertEachRecipientOnce(t, p)
	for _, d := range p.Deliveries() {
		if !strings.HasPrefix(d.Key, fmt.Sprintf("campaign-%d-user-", id)) {
			t.Fatalf("unexpected idempotency key %q", d.Key)
		}
	}
}

// A worker that crashes mid-send may have reached the provider. When another
// worker takes over the expired lease, the message is marked maybe-delivered,
// so a later "failed" is not shown as certainly undelivered.
func TestTakingOverExpiredLeaseMarksMaybeDelivered(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	campaign := enqueue(t, db, 1)
	p := NewProvider(1)
	p.Script = func(key string, attempt int) Fault {
		if attempt == 1 {
			return Fault{} // the crashed worker's request was accepted
		}
		return Fault{Status: 500}
	}
	url := startProvider(t, p)

	a := testWorker(db, url)
	a.Lease = 300 * time.Millisecond
	m, ok, err := a.claim(ctx, "sms")
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	a.deliver(ctx, m) // ...and crashes before record()
	time.Sleep(400 * time.Millisecond)

	b := testWorker(db, url)
	b.MaxAttempts = 2
	runUntilDone(t, db, campaign, 10*time.Second, b)

	var status string
	var maybe bool
	db.QueryRow(ctx, `SELECT status, maybe_delivered FROM messages WHERE campaign_id = $1 AND channel = 'sms'`, campaign).Scan(&status, &maybe)
	if status != "failed" || !maybe {
		t.Fatalf("status=%s maybe_delivered=%v, want failed and true", status, maybe)
	}
	var emailMaybe bool // never claimed twice: must stay unmarked
	db.QueryRow(ctx, `SELECT maybe_delivered FROM messages WHERE campaign_id = $1 AND channel = 'email'`, campaign).Scan(&emailMaybe)
	if emailMaybe {
		t.Fatal("email was not taken over from a crashed worker but is marked")
	}
}
