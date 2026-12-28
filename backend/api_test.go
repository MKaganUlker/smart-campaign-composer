package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
