package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type server struct {
	db      *pgxpool.Pool
	llm     LLM
	llmName string // "mock" or "claude:<model>", shown in the UI
}

func runAPI(ctx context.Context) {
	db, err := connectDB(ctx, env("DATABASE_URL", "postgres://scc:scc@localhost:5432/scc"), envInt("SEED_USERS", 5000))
	if err != nil {
		log.Fatal(err)
	}
	llm, name := newLLM()
	log.Printf("LLM: %s", name)
	s := &server{db: db, llm: llm, llmName: name}
	addr := ":" + env("PORT", "8080")
	log.Printf("api listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, s.routes(env("WEB_DIR", "./web"))))
}

func (s *server) routes(webDir string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"llm": s.llmName})
	})
	mux.HandleFunc("POST /api/campaigns", s.createCampaign)
	mux.HandleFunc("GET /api/campaigns", s.listCampaigns)
	mux.HandleFunc("GET /api/campaigns/{id}", s.getCampaign)
	mux.HandleFunc("POST /api/campaigns/{id}/generate", s.generate)
	mux.HandleFunc("POST /api/campaigns/{id}/approve", s.approve)
	mux.HandleFunc("POST /api/campaigns/{id}/retry-failed", s.retryFailed)
	if webDir != "" {
		if _, err := os.Stat(webDir); err == nil {
			mux.Handle("/", http.FileServer(http.Dir(webDir)))
		}
	}
	return mux
}

// health reports whether the API can reach the database.
func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.db.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "down", "database": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "database": "ok"})
}

type Campaign struct {
	ID       int64    `json:"id"`
	Brief    string   `json:"brief"`
	Rule     Rule     `json:"rule"`
	Summary  string   `json:"summary"`
	Status   string   `json:"status"`
	Content  Content  `json:"content"`
	Audience Audience `json:"audience"`
	// Longest value of each personalisation variable in the audience; the UI
	// uses it to show the same worst-case length the backend enforces.
	MaxLengths map[string]int `json:"max_lengths"`
	// Live delivery state per channel (empty until approved).
	Stats      map[string]*ChannelStats `json:"stats"`
	CreatedAt  time.Time                `json:"created_at"`
	ApprovedAt *time.Time               `json:"approved_at"`
}

// createCampaign: brief -> LLM rule -> validated rule -> audience count -> draft.
func (s *server) createCampaign(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Brief string `json:"brief"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	rule, summary, err := generateSegment(ctx, s.llm, in.Brief)
	if !s.handleLLMError(w, err) {
		return
	}
	ruleJSON, _ := json.Marshal(rule)
	var id int64
	err = s.db.QueryRow(ctx, `INSERT INTO campaigns (brief, rule, summary) VALUES ($1, $2, $3) RETURNING id`,
		in.Brief, ruleJSON, summary).Scan(&id)
	if err != nil {
		serverError(w, err)
		return
	}
	c, err := s.loadCampaign(ctx, id)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

// handleLLMError writes the response for a failed LLM step and reports
// whether the caller may continue.
func (s *server) handleLLMError(w http.ResponseWriter, err error) bool {
	var be *BriefError
	switch {
	case err == nil:
		return true
	case errors.As(err, &be):
		writeError(w, http.StatusUnprocessableEntity, be.Msg)
	default:
		log.Printf("llm error: %v", err)
		writeError(w, http.StatusBadGateway, "LLM servisine ulaşılamadı: "+err.Error())
	}
	return false
}

func (s *server) listCampaigns(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), `SELECT id, brief, status, created_at FROM campaigns ORDER BY id DESC LIMIT 50`)
	if err != nil {
		serverError(w, err)
		return
	}
	type item struct {
		ID        int64     `json:"id"`
		Brief     string    `json:"brief"`
		Status    string    `json:"status"`
		CreatedAt time.Time `json:"created_at"`
	}
	list := []item{} // encode an empty list as [], not null
	list, err = pgx.AppendRows(list, rows, func(row pgx.CollectableRow) (item, error) {
		var it item
		return it, row.Scan(&it.ID, &it.Brief, &it.Status, &it.CreatedAt)
	})
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) getCampaign(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	c, err := s.loadCampaign(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "Kampanya bulunamadı.")
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *server) loadCampaign(ctx context.Context, id int64) (Campaign, error) {
	var c Campaign
	var ruleJSON []byte
	err := s.db.QueryRow(ctx, `SELECT id, brief, rule, summary, status, sms_text, email_subject, email_body, created_at, approved_at
		FROM campaigns WHERE id = $1`, id).Scan(&c.ID, &c.Brief, &ruleJSON, &c.Summary, &c.Status,
		&c.Content.SMS, &c.Content.EmailSubject, &c.Content.EmailBody, &c.CreatedAt, &c.ApprovedAt)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(ruleJSON, &c.Rule); err != nil {
		return c, err
	}
	// Stored rules were validated on the way in; validating again restores
	// Go types (JSON numbers come back as float64) and guards against edits.
	if c.Rule, err = validateRule(c.Rule); err != nil {
		return c, err
	}
	if c.Audience, err = countAudience(ctx, s.db, c.Rule); err != nil {
		return c, err
	}
	if c.MaxLengths, err = variableMaxLengths(ctx, s.db, c.Rule); err != nil {
		return c, err
	}
	c.Stats, err = campaignStats(ctx, s.db, c.ID)
	return c, err
}

// generate streams SMS and email copy as Server-Sent Events:
// "delta" (text chunk), "retry" (answer rejected, stream restarts),
// "done" (final content + remaining issues) or "error".
func (s *server) generate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	c, err := s.loadCampaign(ctx, id)
	if err != nil {
		writeError(w, http.StatusNotFound, "Kampanya bulunamadı.")
		return
	}
	if c.Status != "draft" {
		writeError(w, http.StatusConflict, "Onaylanmış kampanyanın içeriği değiştirilemez.")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	flusher, _ := w.(http.Flusher)
	send := func(event string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if flusher != nil {
			flusher.Flush()
		}
	}

	content, issues, err := generateContent(ctx, s.llm, c.Brief, c.MaxLengths,
		func(event, text string) { send(event, map[string]string{"text": text}) })
	if err != nil {
		var be *BriefError
		if !errors.As(err, &be) {
			log.Printf("llm error: %v", err)
		}
		send("error", map[string]string{"error": "İçerik üretilemedi: " + err.Error()})
		return
	}
	_, err = s.db.Exec(ctx, `UPDATE campaigns SET sms_text = $2, email_subject = $3, email_body = $4
		WHERE id = $1 AND status = 'draft'`, id, content.SMS, content.EmailSubject, content.EmailBody)
	if err != nil {
		log.Printf("save content: %v", err)
		send("error", map[string]string{"error": "İçerik kaydedilemedi."})
		return
	}
	send("done", map[string]any{"content": content, "issues": issues})
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Geçersiz kampanya id.")
		return 0, false
	}
	return id, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// serverError logs the real error and gives the client a generic message, so
// database details never reach the browser.
func serverError(w http.ResponseWriter, err error) {
	log.Printf("internal error: %v", err)
	writeError(w, http.StatusInternalServerError, "Sunucu hatası. Lütfen tekrar deneyin.")
}

// decodeBody reads a JSON body into v (a pointer to a struct of strings) and
// answers 400 itself if the body is unusable. The bytes are checked before
// decoding because encoding/json silently turns invalid UTF-8 into U+FFFD
// ("\xddstanbul" would become "?stanbul" and the city would be lost). NUL is
// checked after decoding because it arrives as the escape \u0000, and
// PostgreSQL cannot store it in text.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	switch {
	case err != nil:
		writeError(w, http.StatusBadRequest, "İstek gövdesi okunamadı ya da 1 MB'tan büyük.")
		return false
	case !utf8.Valid(b):
		writeError(w, http.StatusBadRequest, "İstek gövdesi geçerli UTF-8 değil. Metni UTF-8 olarak gönderin.")
		return false
	case json.Unmarshal(b, v) != nil:
		writeError(w, http.StatusBadRequest, "Geçersiz istek gövdesi.")
		return false
	}
	fields := reflect.ValueOf(v).Elem()
	for i := range fields.NumField() {
		if f := fields.Field(i); f.Kind() == reflect.String && strings.ContainsRune(f.String(), 0) {
			writeError(w, http.StatusBadRequest, "Metin NUL (\\u0000) karakteri içeremez.")
			return false
		}
	}
	return true
}

// approve validates the final (possibly edited) content and enqueues one
// message per consenting user and channel. It is idempotent: the campaign row
// is locked, only a draft can become approved, and messages has a UNIQUE
// (campaign_id, user_id, channel) constraint. A second call answers 200 with
// already_approved=true and changes nothing.
func (s *server) approve(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var content Content
	if !decodeBody(w, r, &content) {
		return
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	var status string
	var ruleJSON []byte
	err = tx.QueryRow(ctx, `SELECT status, rule FROM campaigns WHERE id = $1 FOR UPDATE`, id).Scan(&status, &ruleJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "Kampanya bulunamadı.")
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	already := status != "draft"
	if !already {
		var rule Rule
		json.Unmarshal(ruleJSON, &rule)
		if rule, err = validateRule(rule); err != nil {
			serverError(w, err)
			return
		}
		maxLen, err := variableMaxLengths(ctx, tx, rule)
		if err != nil {
			serverError(w, err)
			return
		}
		if issues := validateContent(content, maxLen); len(issues) > 0 {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "İçerik geçersiz.", "issues": issues})
			return
		}
		if aud, err := countAudience(ctx, tx, rule); err != nil || aud.SMS+aud.Email == 0 {
			writeError(w, http.StatusUnprocessableEntity, "Kitlede izinli kullanıcı yok; gönderilecek mesaj yok.")
			return
		}
		_, err = tx.Exec(ctx, `UPDATE campaigns SET status = 'approved', approved_at = now(),
			sms_text = $2, email_subject = $3, email_body = $4 WHERE id = $1`,
			id, content.SMS, content.EmailSubject, content.EmailBody)
		if err != nil {
			serverError(w, err)
			return
		}
		where, args := rule.where(1)
		for _, ch := range []string{"sms", "email"} {
			// ch comes from the fixed list above, never from input. Consent is
			// filtered here and checked again right before sending.
			_, err = tx.Exec(ctx, `INSERT INTO messages (campaign_id, user_id, channel)
				SELECT $1, id, '`+ch+`' FROM users WHERE `+ch+`_opt_in AND `+where+`
				ON CONFLICT (campaign_id, user_id, channel) DO NOTHING`, append([]any{id}, args...)...)
			if err != nil {
				serverError(w, err)
				return
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		serverError(w, err)
		return
	}
	c, err := s.loadCampaign(ctx, id)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"already_approved": already, "campaign": c})
}

// retryFailed puts the failed messages of an approved campaign back in the
// queue, for example after a provider outage used up all attempts. Nothing
// else changes: the worker uses the same idempotency key, reads consent again
// and goes through the shared rate limiter. Only rows that are failed right
// now are touched, so a second click finds nothing to do.
func (s *server) retryFailed(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var status string
	err := s.db.QueryRow(r.Context(), `SELECT status FROM campaigns WHERE id = $1`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "Kampanya bulunamadı.")
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	if status != "approved" {
		writeError(w, http.StatusConflict, "Yalnız onaylanmış bir kampanyanın mesajları yeniden gönderilebilir.")
		return
	}
	tag, err := s.db.Exec(r.Context(), `UPDATE messages
		SET status = 'queued', next_attempt_at = now(), retry_from = attempts, last_error = ''
		WHERE campaign_id = $1 AND status = 'failed'`, id)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"requeued": tag.RowsAffected()})
}
