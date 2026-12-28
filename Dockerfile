# One image for api, worker and provider. The Vue app is built and served by the api.

FROM node:22-alpine AS web
WORKDIR /web
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

# `make test` builds this stage: frontend unit tests run during the build.
FROM web AS web-test
RUN npm test

FROM golang:1.25-alpine AS go
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 go build -o /app .

# `make test` runs this stage against a throwaway PostgreSQL.
FROM go AS go-test
CMD ["go", "test", "-count=1", "-v", "./..."]

FROM alpine:3.22
WORKDIR /srv
COPY --from=go /app /usr/local/bin/app
COPY --from=web /web/dist ./web
ENTRYPOINT ["app"]
CMD ["api"]
