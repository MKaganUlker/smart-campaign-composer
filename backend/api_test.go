package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testServer(t *testing.T) (*server, http.Handler) {
	s := &server{db: testDB(t), llm: mockLLM{}}
	return s, s.routes("")
}

func doJSON(t *testing.T, h http.Handler, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, &buf))
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

const exampleBrief = "Son 30 günde sepetine ürün ekleyip alışveriş yapmayan İstanbul'daki kullanıcılara %30 indirim hatırlatması gönder. Samimi ama kısa olsun."

func TestCreateCampaignReturnsRuleAndAudience(t *testing.T) {
	_, h := testServer(t)
	rec, out := doJSON(t, h, "POST", "/api/campaigns", map[string]string{"brief": exampleBrief})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	aud := out["audience"].(map[string]any)
	if aud["total"].(float64) == 0 || aud["sms"].(float64) > aud["total"].(float64) {
		t.Fatalf("unexpected audience %v", aud)
	}
}

func TestCreateCampaignWithUnsupportedBriefIs422(t *testing.T) {
	_, h := testServer(t)
	rec, out := doJSON(t, h, "POST", "/api/campaigns", map[string]string{"brief": "30 yaşından büyük kullanıcılara gönder"})
	if rec.Code != http.StatusUnprocessableEntity || out["error"] == "" {
		t.Fatalf("expected 422 with an error message, got %d %s", rec.Code, rec.Body)
	}
}

func TestGenerateStreamsContentAndSavesIt(t *testing.T) {
	_, h := testServer(t)
	_, created := doJSON(t, h, "POST", "/api/campaigns", map[string]string{"brief": exampleBrief})
	id := int(created["id"].(float64))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", fmt.Sprintf("/api/campaigns/%d/generate", id), nil))
	body := rec.Body.String()
	if !strings.Contains(body, "event: delta") || !strings.Contains(body, "event: done") {
		t.Fatalf("expected streamed deltas and a done event, got:\n%s", body)
	}
	_, got := doJSON(t, h, "GET", fmt.Sprintf("/api/campaigns/%d", id), nil)
	if got["content"].(map[string]any)["sms"] == "" {
		t.Fatal("generated content must be saved on the draft")
	}
}

func TestInfoTellsWhichLLMIsUsed(t *testing.T) {
	s, h := testServer(t)
	s.llmName = "mock"
	rec, out := doJSON(t, h, "GET", "/api/info", nil)
	if rec.Code != http.StatusOK || out["llm"] != "mock" {
		t.Fatalf("got %d %v", rec.Code, out)
	}
}

// Bodies are checked before JSON decoding: Go's decoder silently turns
// invalid UTF-8 into U+FFFD, and PostgreSQL rejects NUL with a raw error.
func TestBadBytesInBodyAre400AndNoRawDatabaseError(t *testing.T) {
	_, h := testServer(t)
	_, created := doJSON(t, h, "POST", "/api/campaigns", map[string]string{"brief": exampleBrief})
	approvePath := fmt.Sprintf("/api/campaigns/%d/approve", int(created["id"].(float64)))
	cases := []struct{ path, body string }{
		{"/api/campaigns", "{\"brief\":\"son 30 gunde alisveris yapan \xddstanbul kullanicilari\"}"},
		{"/api/campaigns", `{"brief":"Ankara kullanıcıları\u0000"}`},
		{approvePath, `{"sms":"Merhaba\u0000","email_subject":"Konu","email_body":"Metin"}`},
		{approvePath, "{\"sms\":\"Merhaba \xff\",\"email_subject\":\"Konu\",\"email_body\":\"Metin\"}"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", c.path, strings.NewReader(c.body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s %q: status %d, want 400: %s", c.path, c.body, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "SQLSTATE") {
			t.Errorf("raw database error leaked: %s", rec.Body)
		}
	}
}
