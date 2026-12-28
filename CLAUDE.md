# CLAUDE.md

Smart Campaign Composer: brief -> LLM audience rule -> streamed SMS/email copy -> human approval -> queue -> mock provider -> live dashboard.

## Commands
- `docker compose up --build` — whole system on http://localhost:8080 (mock LLM unless `ANTHROPIC_API_KEY` is set). Provider stats: http://localhost:8081/stats
- `make test` — Go tests against a throwaway PostgreSQL + frontend unit tests, all in Docker. Needs only Docker.
- No local Go/make? `docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v "$PWD:/repo" -w /repo docker:cli sh -c "apk add -q make && make test"`
- `make eval-claude` — eval set against real Claude (billed, needs `ANTHROPIC_API_KEY`).

## Layout
- `backend/` one Go package `main`, one binary with three roles: `app api | worker | provider` (see `main.go`).
  - `segment.go` rule whitelist + SQL builder, `llm.go` prompts/parsing/repair, `llm_mock.go`, `llm_claude.go`
  - `content.go` variables and length limits, `api.go` HTTP, `worker.go` queue/retry, `ratelimit.go`, `provider.go` mock provider, `metrics.go`
  - `evals/cases.json` brief eval set (`eval_test.go`)
- `frontend/` Vue 3 + Vite, no router/store. `src/content.js` and `src/api.js` hold the testable logic (`*.test.js`). `GET /api/info` tells the UI which LLM runs.

## Rules
- Code, comments, commit messages: English. User-facing strings (UI, API error messages): Turkish. README/DECISIONS: Turkish.
- LLM output is never SQL: rules go through `validateRule` and `Rule.where` (whitelisted columns, bind parameters).
- Never drop part of a brief and return a wider audience: the mock refuses on leftover numbers, negations (olmayan, değil, -mayan, -mamış) or unattached time windows, and the Claude prompt says "unsupported". Add a case to `evals/cases.json` for every new phrasing.
- Every message send uses the fixed key `campaign-<id>-user-<id>-<channel>`; never generate a new key on retry.
- All sends go through `rateLimiter.wait`; do not add HTTP-level retries (see comment in `worker.post`).
- Write the failing test first for queue, consent, rate-limit and length behaviour. Tests must not bind-mount source.
- Schema changes: add columns with `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` in `db.go`; existing database volumes must keep working.
- Request bodies go through `decodeBody` (UTF-8 and NUL checks); internal errors through `serverError`, never `err.Error()` to the client.
- Windows: run Docker from Git Bash with `MSYS_NO_PATHCONV=1` and `$(pwd -W)`, from PowerShell with `${PWD}`.
- Keep it small: no new services or layers without a reason in DECISIONS.md.
