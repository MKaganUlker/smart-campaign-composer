package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// rateLimiter spaces sends evenly: with 100/s, one slot about every 10 ms per
// channel. The "next free slot" lives in one PostgreSQL row per channel, so
// every worker process draws from the same schedule; adding workers adds
// throughput up to the limit, never beyond it.
//
// Each call atomically takes the next slot (UPDATE ... RETURNING) and sleeps
// until it. Slots are spread evenly, so no 1-second window can hold more than
// `perSecond` sends, not even across calendar-second boundaries.
//
// The slots are 5% wider than 1s/limit (~95/s for a limit of 100). The
// provider counts requests when they arrive, and the time between taking a
// slot and the request arriving varies by a few milliseconds (database read,
// network). Without headroom that jitter occasionally squeezes 101 requests
// into one second on the provider side.
const rateHeadroom = 1.05

type rateLimiter struct {
	db       *pgxpool.Pool
	interval time.Duration
}

func newRateLimiter(db *pgxpool.Pool, perSecond int) *rateLimiter {
	return &rateLimiter{db: db, interval: time.Duration(float64(time.Second) / float64(perSecond) * rateHeadroom)}
}

func (l *rateLimiter) wait(ctx context.Context, channel string) error {
	// The database clock is the single clock all workers agree on: it returns
	// how long this worker has to wait for its slot.
	var waitSeconds float64
	err := l.db.QueryRow(ctx, `
		UPDATE rate_limits
		SET next_slot = greatest(next_slot, clock_timestamp()) + make_interval(secs => $2)
		WHERE channel = $1
		RETURNING extract(epoch FROM (next_slot - make_interval(secs => $2) - clock_timestamp()))::float8`,
		channel, l.interval.Seconds()).Scan(&waitSeconds)
	if err != nil {
		return err
	}
	if waitSeconds <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(waitSeconds * float64(time.Second))):
		return nil
	}
}
