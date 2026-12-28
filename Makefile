TEST_COMPOSE = docker compose -f docker-compose.test.yml

.PHONY: up down test

up:
	docker compose up --build

down:
	docker compose down -v

# Needs only Docker: Go and frontend tests run inside containers.
test:
	docker build --target web-test -t smart-campaign-composer-webtest .
	$(TEST_COMPOSE) build
	$(TEST_COMPOSE) run --rm test; status=$$?; $(TEST_COMPOSE) down -v; exit $$status
