package api

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

const (
	outboxPollLimit    = 100
	outboxFallbackPoll = 250 * time.Millisecond
	outboxMinBackoff   = 100 * time.Millisecond
	outboxMaxBackoff   = 2 * time.Second
)

// OutboxSinkAdapter is the ratified delivery seam for committed main outbox events.
type OutboxSinkAdapter interface {
	Deliver(ctx context.Context, ev kernel.OutboxEvent) error
}

// OutboxPoller delivers committed main outbox events in strict outbox_seq order.
type OutboxPoller struct {
	store  kernel.KernelStore
	sink   OutboxSinkAdapter
	logger *slog.Logger
}

// NewOutboxPoller builds an OutboxPoller backed by store and sink.
func NewOutboxPoller(store kernel.KernelStore, sink OutboxSinkAdapter, logger *slog.Logger) *OutboxPoller {
	if logger == nil {
		logger = slog.Default()
	}
	return &OutboxPoller{
		store:  store,
		sink:   sink,
		logger: logger,
	}
}

// Run listens for outbox notifications, polls with a jittered fallback, and delivers
// events at-least-once without skipping failed entries.
func (p *OutboxPoller) Run(ctx context.Context) error {
	if p.store == nil || p.sink == nil {
		return errors.New("outbox poller requires non-nil store and sink")
	}

	logger := p.logger
	if logger == nil {
		logger = slog.Default()
	}

	sigCh := make(chan struct{}, 1)
	signal := func() {
		select {
		case sigCh <- struct{}{}:
		default:
		}
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := p.store.ListenOutbox(ctx, signal); err != nil && ctx.Err() == nil {
			logger.Warn("outbox_listen_exited", "err", redactLogString(err.Error()))
		}
	}()
	defer wg.Wait()

	var (
		cursor            string
		pending           []kernel.OutboxEvent
		pendingNextCursor string
		backoff           = outboxMinBackoff
	)

	for {
		if ctx.Err() != nil {
			return nil
		}

		if len(pending) > 0 {
			ev := pending[0]
			if err := p.sink.Deliver(ctx, ev); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				logger.Warn(
					"outbox_deliver_failed",
					"event_id", redactLogString(ev.EventID),
					"outbox_seq", outboxSeqValue(ev.OutboxSeq),
					"err", redactLogString(err.Error()),
					"retry_in_ms", backoff.Milliseconds(),
				)
				if !sleepCtx(ctx, jitteredDelay(backoff)) {
					return nil
				}
				backoff = nextBackoff(backoff)
				continue
			}

			pending = pending[1:]
			backoff = outboxMinBackoff
			if len(pending) == 0 {
				cursor = pendingNextCursor
				pendingNextCursor = ""
			}
			continue
		}

		events, nextCursor, err := p.store.PollOutbox(ctx, cursor, outboxPollLimit)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ce *kernel.ConstraintError
			if errors.As(err, &ce) && ce.Code == "CURSOR_EXPIRED" {
				logger.Warn(
					"outbox_cursor_expired",
					"err", redactLogString(ce.Error()),
					"fix_hint", redactLogString(ce.FixHint),
				)
				cursor = ""
				if !sleepCtx(ctx, jitteredDelay(outboxMinBackoff)) {
					return nil
				}
				continue
			}
			logger.Warn(
				"outbox_poll_failed",
				"err", redactLogString(err.Error()),
				"retry_in_ms", backoff.Milliseconds(),
			)
			if !sleepCtx(ctx, jitteredDelay(backoff)) {
				return nil
			}
			backoff = nextBackoff(backoff)
			continue
		}

		backoff = outboxMinBackoff
		if len(events) > 0 {
			pending = events
			pendingNextCursor = nextCursor
			continue
		}

		timer := time.NewTimer(jitteredDelay(outboxFallbackPoll))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-sigCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func outboxSeqValue(seq *int64) int64 {
	if seq == nil {
		return 0
	}
	return *seq
}

func jitteredDelay(base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	spread := base / 4
	if spread <= 0 {
		return base
	}
	return base + time.Duration(rand.Int64N(int64(spread)))
}

func nextBackoff(cur time.Duration) time.Duration {
	next := cur * 2
	if next < outboxMinBackoff {
		return outboxMinBackoff
	}
	if next > outboxMaxBackoff {
		return outboxMaxBackoff
	}
	return next
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
