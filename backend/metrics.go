package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// llmCounters counts LLM pipeline outcomes in this API process.
var llmCounters = struct {
	sync.Mutex
	m map[string]int // "task/result"
}{m: map[string]int{}}

// countLLM records one outcome: result is ok, rejected (unsupported or
// ambiguous brief), invalid_output (answer failed validation) or error.
func countLLM(task, result string) {
	llmCounters.Lock()
	llmCounters.m[task+"/"+result]++
	llmCounters.Unlock()
}

// ChannelStats is the live delivery state of one channel of a campaign.
type ChannelStats struct {
	Queued         int `json:"queued"`
	Sending        int `json:"sending"`
	Sent           int `json:"sent"`
	Failed         int `json:"failed"`
	Skipped        int `json:"skipped"`
	Retrying       int `json:"retrying"` // queued messages that already failed once
	SentLastSecond int `json:"sent_last_second"`
	// Failed or skipped, but some attempt may have reached the provider.
	MaybeDelivered int `json:"maybe_delivered"`
}

func campaignStats(ctx context.Context, db querier, campaignID int64) (map[string]*ChannelStats, error) {
	out := map[string]*ChannelStats{"sms": {}, "email": {}}
	for ch, s := range out {
		err := db.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE status = 'queued'),
			count(*) FILTER (WHERE status = 'sending'),
			count(*) FILTER (WHERE status = 'sent'),
			count(*) FILTER (WHERE status = 'failed'),
			count(*) FILTER (WHERE status = 'skipped'),
			count(*) FILTER (WHERE status = 'queued' AND attempts > 0),
			count(*) FILTER (WHERE sent_at > now() - interval '1 second'),
			count(*) FILTER (WHERE status IN ('failed', 'skipped') AND maybe_delivered)
			FROM messages WHERE campaign_id = $1 AND channel = $2`, campaignID, ch).
			Scan(&s.Queued, &s.Sending, &s.Sent, &s.Failed, &s.Skipped, &s.Retrying, &s.SentLastSecond, &s.MaybeDelivered)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// metrics serves Prometheus text format. Queue numbers come from the
// database, so they cover all worker processes.
func (s *server) metrics(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var b strings.Builder

	b.WriteString("# HELP scc_messages Messages by channel and status.\n# TYPE scc_messages gauge\n")
	rows, err := s.db.Query(ctx, `SELECT channel, status, count(*) FROM messages GROUP BY 1, 2 ORDER BY 1, 2`)
	if err != nil {
		log.Printf("metrics: %v", err)
		http.Error(w, "metrics unavailable", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var ch, st string
		var n int
		rows.Scan(&ch, &st, &n)
		fmt.Fprintf(&b, "scc_messages{channel=%q,status=%q} %d\n", ch, st, n)
	}
	rows.Close()

	b.WriteString("# HELP scc_messages_sent_last_second Messages accepted by the provider in the last second.\n# TYPE scc_messages_sent_last_second gauge\n")
	for _, ch := range []string{"sms", "email"} {
		var n int
		s.db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE channel = $1 AND sent_at > now() - interval '1 second'`, ch).Scan(&n)
		fmt.Fprintf(&b, "scc_messages_sent_last_second{channel=%q} %d\n", ch, n)
	}

	b.WriteString("# HELP scc_messages_maybe_delivered Failed or skipped messages that the provider may have accepted (an attempt timed out or lost the connection).\n# TYPE scc_messages_maybe_delivered gauge\n")
	for _, ch := range []string{"sms", "email"} {
		var n int
		s.db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE channel = $1 AND status IN ('failed', 'skipped') AND maybe_delivered`, ch).Scan(&n)
		fmt.Fprintf(&b, "scc_messages_maybe_delivered{channel=%q} %d\n", ch, n)
	}

	b.WriteString("# HELP scc_campaigns Campaigns by status.\n# TYPE scc_campaigns gauge\n")
	rows, err = s.db.Query(ctx, `SELECT status, count(*) FROM campaigns GROUP BY 1 ORDER BY 1`)
	if err == nil {
		for rows.Next() {
			var st string
			var n int
			rows.Scan(&st, &n)
			fmt.Fprintf(&b, "scc_campaigns{status=%q} %d\n", st, n)
		}
		rows.Close()
	}

	b.WriteString("# HELP scc_llm_requests_total LLM pipeline outcomes in this API process.\n# TYPE scc_llm_requests_total counter\n")
	llmCounters.Lock()
	keys := make([]string, 0, len(llmCounters.m))
	for k := range llmCounters.m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		task, result, _ := strings.Cut(k, "/")
		fmt.Fprintf(&b, "scc_llm_requests_total{task=%q,result=%q} %d\n", task, result, llmCounters.m[k])
	}
	llmCounters.Unlock()

	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	w.Write([]byte(b.String()))
}
