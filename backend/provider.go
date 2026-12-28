package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Provider is a mock SMS/email provider. Like many real providers it
// deduplicates by the Idempotency-Key header: a repeated key returns the
// original message id and is not delivered again. It injects failures so the
// worker's retry logic is exercised for real:
//   - 500 errors
//   - 429 with Retry-After, alternating between seconds and HTTP-date format
//   - "accepted, then connection dropped": the message is stored but the
//     client never gets a response
//   - random latency
//
// It also records every request so tests can count deliveries and measure
// the request rate per channel.
type Provider struct {
	ErrorRate     float64
	RateLimitRate float64
	DropRate      float64
	MaxDelay      time.Duration
	// Script, if set, decides the outcome instead of the random rates
	// (used by tests). attempt starts at 1 for each idempotency key.
	Script func(key string, attempt int) Fault

	mu         sync.Mutex
	rnd        *rand.Rand
	byKey      map[string]Delivery
	deliveries []Delivery // unique accepted messages, in arrival order
	attempts   map[string]int
	arrivals   map[string][]time.Time // every request per channel
	duplicates int                    // requests with an already accepted key
	n429       int
}

// Fault describes how the provider answers one request. Zero value = success.
type Fault struct {
	Status     int    // 500, 429, ...
	RetryAfter string // Retry-After header for 429
	Drop       bool   // accept the message, then close the connection
}

type Delivery struct {
	ID      string `json:"id"`
	Key     string `json:"key"`
	Channel string `json:"channel"`
	To      string `json:"to"`
	Subject string `json:"subject,omitempty"`
	Body    string `json:"body"`
}

func NewProvider(seed int64) *Provider {
	return &Provider{
		rnd:      rand.New(rand.NewSource(seed)),
		byKey:    map[string]Delivery{},
		attempts: map[string]int{},
		arrivals: map[string][]time.Time{},
	}
}

func runProvider() {
	p := NewProvider(time.Now().UnixNano())
	p.ErrorRate = float64(envInt("MOCK_ERROR_PERCENT", 5)) / 100
	p.RateLimitRate = float64(envInt("MOCK_429_PERCENT", 5)) / 100
	p.DropRate = float64(envInt("MOCK_DROP_PERCENT", 2)) / 100
	p.MaxDelay = time.Duration(envInt("MOCK_MAX_DELAY_MS", 200)) * time.Millisecond
	addr := ":" + env("PORT", "8081")
	log.Printf("mock provider listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, p.Handler()))
}

func (p *Provider) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /send", p.send)
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, p.Stats()) })
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok"})
	})
	return mux
}

func (p *Provider) send(w http.ResponseWriter, r *http.Request) {
	var d Delivery
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil || d.To == "" || d.Body == "" ||
		(d.Channel != "sms" && d.Channel != "email") {
		writeError(w, http.StatusBadRequest, "channel, to and body are required")
		return
	}
	d.Key = r.Header.Get("Idempotency-Key")
	if d.Key == "" {
		writeError(w, http.StatusBadRequest, "Idempotency-Key header is required")
		return
	}

	p.mu.Lock()
	p.arrivals[d.Channel] = append(p.arrivals[d.Channel], time.Now())
	p.attempts[d.Key]++
	fault := p.pickFault(d.Key)
	delay := time.Duration(0)
	if p.MaxDelay > 0 {
		delay = time.Duration(p.rnd.Int63n(int64(p.MaxDelay)))
	}
	p.mu.Unlock()
	time.Sleep(delay)

	switch {
	case fault.Status == http.StatusTooManyRequests:
		w.Header().Set("Retry-After", fault.RetryAfter)
		writeError(w, fault.Status, "rate limited")
		return
	case fault.Status != 0:
		writeError(w, fault.Status, "provider error")
		return
	}

	id, duplicate := p.accept(d)
	if fault.Drop {
		// The message is accepted, but the client never hears about it.
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				conn.Close()
				return
			}
		}
		panic(http.ErrAbortHandler) // fallback: abort the response
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "duplicate": duplicate})
}

// pickFault must be called with p.mu held.
func (p *Provider) pickFault(key string) Fault {
	if p.Script != nil {
		return p.Script(key, p.attempts[key])
	}
	x := p.rnd.Float64()
	switch {
	case x < p.ErrorRate:
		return Fault{Status: http.StatusInternalServerError}
	case x < p.ErrorRate+p.RateLimitRate:
		p.n429++
		// Alternate between the two Retry-After formats allowed by RFC 9110.
		if p.n429%2 == 0 {
			return Fault{Status: 429, RetryAfter: strconv.Itoa(1 + p.rnd.Intn(2))}
		}
		return Fault{Status: 429, RetryAfter: time.Now().Add(2 * time.Second).UTC().Format(http.TimeFormat)}
	case x < p.ErrorRate+p.RateLimitRate+p.DropRate:
		return Fault{Drop: true}
	}
	return Fault{}
}

func (p *Provider) accept(d Delivery) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if prev, ok := p.byKey[d.Key]; ok {
		p.duplicates++
		return prev.ID, true
	}
	d.ID = fmt.Sprintf("msg_%d", len(p.deliveries)+1)
	p.byKey[d.Key] = d
	p.deliveries = append(p.deliveries, d)
	return d.ID, false
}

type ProviderStats struct {
	Requests          map[string]int `json:"requests"`
	Delivered         int            `json:"delivered"`          // unique messages
	DuplicateRequests int            `json:"duplicate_requests"` // deduplicated by key
	// Highest number of requests seen in any 1-second window, per channel.
	MaxPerSecond map[string]int `json:"max_per_second"`
}

func (p *Provider) Stats() ProviderStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := ProviderStats{Requests: map[string]int{}, MaxPerSecond: map[string]int{},
		Delivered: len(p.deliveries), DuplicateRequests: p.duplicates}
	for ch, times := range p.arrivals {
		s.Requests[ch] = len(times)
		s.MaxPerSecond[ch] = maxInWindow(times, time.Second)
	}
	return s
}

// Deliveries returns a copy of all unique accepted messages.
func (p *Provider) Deliveries() []Delivery {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Delivery(nil), p.deliveries...)
}

// maxInWindow is the largest number of timestamps inside any window of the
// given length (sliding window, not calendar seconds).
func maxInWindow(times []time.Time, window time.Duration) int {
	ts := append([]time.Time(nil), times...)
	sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	best, start := 0, 0
	for end := range ts {
		for ts[end].Sub(ts[start]) >= window {
			start++
		}
		best = max(best, end-start+1)
	}
	return best
}
