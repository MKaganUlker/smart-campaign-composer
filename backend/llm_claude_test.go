package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// fakeAnthropic imitates the streaming Messages API wire format. It checks the
// request and streams back the given answer in small text deltas. This tests
// our Claude client code (request shape, stream parsing, repair round); it is
// not a test of the real model.
func fakeAnthropic(t *testing.T, answers []string, bodies *[]map[string]any) *httptest.Server {
	call := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The SDK sends the key as x-api-key or as a bearer token depending on version.
		keyOK := r.Header.Get("X-Api-Key") == "test-key" || r.Header.Get("Authorization") == "Bearer test-key"
		if r.URL.Path != "/v1/messages" || !keyOK || r.Header.Get("Anthropic-Version") == "" {
			t.Errorf("unexpected request %s %s headers=%v", r.Method, r.URL.Path, r.Header)
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(raw, &body)
		*bodies = append(*bodies, body)

		answer := answers[min(call, len(answers)-1)]
		call++
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event string, data string) { fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data) }
		send("message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-6","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`)
		send("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		for i := 0; i < len(answer); i += 10 {
			chunk, _ := json.Marshal(answer[i:min(i+10, len(answer))])
			send("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":`+string(chunk)+`}}`)
		}
		send("content_block_stop", `{"type":"content_block_stop","index":0}`)
		send("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":20}}`)
		send("message_stop", `{"type":"message_stop"}`)
	}))
}

func fakeClaude(url string) *claudeLLM {
	return &claudeLLM{
		client: anthropic.NewClient(option.WithAPIKey("test-key"), option.WithBaseURL(url), option.WithMaxRetries(0)),
		model:  "claude-opus-5-6",
	}
}

func TestClaudeClientSegmentWithRepairRound(t *testing.T) {
	var bodies []map[string]any
	srv := fakeAnthropic(t, []string{
		`{"status":"ok","summary":"x","conditions":[{"field":"age","op":"gte","value":30}]}`, // invalid field
		`{"status":"ok","summary":"Ankara","conditions":[{"field":"city","op":"eq","value":"Ankara"}]}`,
	}, &bodies)
	defer srv.Close()

	rule, _, err := generateSegment(context.Background(), fakeClaude(srv.URL), "Ankara'daki kullanıcılar")
	if err != nil {
		t.Fatal(err)
	}
	if len(rule.Conditions) != 1 || rule.Conditions[0].Value != "Ankara" || len(bodies) != 2 {
		t.Fatalf("rule=%+v requests=%d", rule, len(bodies))
	}
	first := bodies[0]
	if first["model"] != "claude-opus-5-6" || first["stream"] != true {
		t.Errorf("model/stream not sent: %v", first)
	}
	if !strings.Contains(fmt.Sprint(first["system"]), "untrusted user input") {
		t.Errorf("system prompt missing: %v", first["system"])
	}
	if cfg, _ := first["output_config"].(map[string]any); cfg["effort"] != "low" {
		t.Errorf("effort not sent: %v", first["output_config"])
	}
	// Repair round: user, rejected assistant answer, user feedback.
	msgs, _ := bodies[1]["messages"].([]any)
	if len(msgs) != 3 || !strings.Contains(fmt.Sprint(msgs[2]), "desteklenmeyen alan") {
		t.Fatalf("repair request should carry the validator error, got %v", msgs)
	}
}

func TestClaudeClientStreamsContent(t *testing.T) {
	var bodies []map[string]any
	srv := fakeAnthropic(t, []string{`{"sms":"Merhaba {{first_name}}, %30 indirim!","email_subject":"Fırsat","email_body":"Merhaba"}`}, &bodies)
	defer srv.Close()

	var streamed strings.Builder
	c, issues, err := generateContent(context.Background(), fakeClaude(srv.URL), "brief", longNames,
		func(event, text string) {
			if event == "delta" {
				streamed.WriteString(text)
			}
		})
	if err != nil || len(issues) != 0 || c.SMS != "Merhaba {{first_name}}, %30 indirim!" {
		t.Fatalf("c=%+v issues=%v err=%v", c, issues, err)
	}
	if !strings.Contains(streamed.String(), `"sms"`) {
		t.Fatalf("deltas were not forwarded: %q", streamed.String())
	}
}
