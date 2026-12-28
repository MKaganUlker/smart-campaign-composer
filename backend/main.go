// Smart Campaign Composer: one binary, three roles.
//
//	app api       HTTP API + Vue frontend (also migrates and seeds the database)
//	app worker    sends queued messages to the provider
//	app provider  mock SMS/email provider with injected failures
package main

import (
	"context"
	"log"
	"os"
	"strconv"
)

func main() {
	mode := "api"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	ctx := context.Background()
	switch mode {
	case "api":
		runAPI(ctx)
	case "worker":
		runWorker(ctx)
	case "provider":
		runProvider()
	default:
		log.Fatalf("unknown mode %q (use api, worker or provider)", mode)
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return fallback
}
