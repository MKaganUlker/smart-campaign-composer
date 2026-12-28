TEST_COMPOSE = docker compose -f docker-compose.test.yml

.PHONY: up down test eval-claude

up:
	docker compose up --build

down:
	docker compose down -v

# Needs only Docker: Go and frontend tests run inside containers.
test:
	docker build --target web-test -t smart-campaign-composer-webtest .
	$(TEST_COMPOSE) build
	$(TEST_COMPOSE) run --rm test; status=$$?; $(TEST_COMPOSE) down -v; exit $$status

# Runs evals/cases.json against real Claude (billed API calls). Needs
# ANTHROPIC_API_KEY in the environment; ANTHROPIC_MODEL is optional.
eval-claude:
	$(TEST_COMPOSE) build test
	$(TEST_COMPOSE) run --rm --no-deps -e EVAL_LLM=claude -e ANTHROPIC_API_KEY -e ANTHROPIC_MODEL test \
		go test -count=1 -run TestEval -v ./...
