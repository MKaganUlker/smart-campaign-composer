package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

var goodContent = Content{SMS: "Merhaba {{first_name}}, sepetin seni bekliyor!", EmailSubject: "{{first_name}}, %30 indirim", EmailBody: "Merhaba {{first_name}}"}

func createTestCampaign(t *testing.T, h http.Handler) int {
	t.Helper()
	rec, out := doJSON(t, h, "POST", "/api/campaigns", map[string]string{"brief": exampleBrief})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	return int(out["id"].(float64))
}

func TestApproveTwiceEnqueuesEachMessageOnce(t *testing.T) {
	s, h := testServer(t)
	id := createTestCampaign(t, h)
	path := fmt.Sprintf("/api/campaigns/%d/approve", id)

	// Ten concurrent approvals (double click, two tabs, client retry).
	var wg sync.WaitGroup
	codes := make([]int, 10)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec, _ := doJSON(t, h, "POST", path, goodContent)
			codes[i] = rec.Code
		}(i)
	}
	wg.Wait()
	for _, c := range codes {
		if c != http.StatusOK {
			t.Fatalf("every approval should answer 200, got %v", codes)
		}
	}

	var total, distinct, sms, email int
	s.db.QueryRow(context.Background(), `SELECT count(*), count(DISTINCT (user_id, channel)),
		count(*) FILTER (WHERE channel = 'sms'), count(*) FILTER (WHERE channel = 'email')
		FROM messages WHERE campaign_id = $1`, id).Scan(&total, &distinct, &sms, &email)
	_, c := doJSON(t, h, "GET", fmt.Sprintf("/api/campaigns/%d", id), nil)
	aud := c["audience"].(map[string]any)
	if total != distinct || sms != int(aud["sms"].(float64)) || email != int(aud["email"].(float64)) {
		t.Fatalf("total=%d distinct=%d sms=%d email=%d audience=%v", total, distinct, sms, email, aud)
	}
	if c["status"] != "approved" {
		t.Fatalf("status %v", c["status"])
	}
}

func TestApproveRejectsSMSTooLongForLongestNameInAudience(t *testing.T) {
	s, h := testServer(t)
	id := createTestCampaign(t, h)
	ctx := context.Background()
	// Give one user in the audience a 30-character first name.
	_, err := s.db.Exec(ctx, `UPDATE users SET first_name = repeat('A', 30) WHERE id = (
		SELECT id FROM users WHERE city = 'İstanbul' AND last_cart_add_at >= now() - interval '30 days'
		AND (last_purchase_at IS NULL OR last_purchase_at < now() - interval '30 days') LIMIT 1)`)
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Exec(ctx, `UPDATE users SET first_name = 'Ayşe' WHERE first_name = repeat('A', 30)`)

	content := goodContent
	content.SMS = strings.Repeat("x", 135) + "{{first_name}}" // 149 as typed, 165 for that user
	rec, out := doJSON(t, h, "POST", fmt.Sprintf("/api/campaigns/%d/approve", id), content)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d %s", rec.Code, rec.Body)
	}
	if out["issues"] == nil {
		t.Fatal("response must list the issues")
	}
	var n int
	s.db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE campaign_id = $1`, id).Scan(&n)
	if n != 0 {
		t.Fatalf("nothing may be enqueued for invalid content, got %d", n)
	}
}
