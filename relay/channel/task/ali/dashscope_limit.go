package ali

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/samber/hot"
)

// Shared by interactive GETs and polling workers in this process. A busy
// interactive read can use its stored task snapshot instead of queuing.
var ErrQueryBusy = errors.New("DashScope video query capacity reached")

const querySpacing = time.Second / 4

type queryBudget struct {
	slots       chan struct{}
	mu          sync.Mutex
	next        time.Time
	pausedUntil time.Time
}

var (
	budgetsMu sync.Mutex
	budgets   = hot.NewHotCache[[32]byte, *queryBudget](hot.LRU, 1024).Build()
)

// Response caching isolates proxies and task IDs. The upstream query budget
// deliberately spans both, including channels that reuse the same credential.
func budgetFor(base, key string) *queryBudget {
	id := sha256.Sum256([]byte(strings.TrimRight(base, "/") + "\x00" + key))
	budgetsMu.Lock()
	defer budgetsMu.Unlock()
	b, found, _ := budgets.Get(id)
	if !found {
		b = &queryBudget{slots: make(chan struct{}, constant.DashScopeQueryConcurrency)}
		budgets.Set(id, b)
	}
	return b
}

func (b *queryBudget) acquire(ctx context.Context, realtime bool) error {
	if realtime {
		select {
		case b.slots <- struct{}{}:
		default:
			return ErrQueryBusy
		}
	} else {
		select {
		case b.slots <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// Pace starts even when the provider responds in milliseconds. Only
	// admitted queries wait here, never a queue of client HTTP requests.
	for {
		b.mu.Lock()
		now := time.Now()
		wait := b.next.Sub(now)
		paused := now.Before(b.pausedUntil)
		if !paused && wait <= 0 && ctx.Err() == nil {
			b.next = now.Add(querySpacing)
			b.mu.Unlock()
			return nil
		}
		b.mu.Unlock()
		if paused {
			b.release()
			return ErrQueryBusy
		}
		select {
		case <-ctx.Done():
			b.release()
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (b *queryBudget) release() { <-b.slots }

func (b *queryBudget) pause(retryAfter string) {
	now := time.Now()
	until := now.Add(15 * time.Second)
	if seconds, err := strconv.ParseUint(retryAfter, 10, 32); err == nil && seconds > 0 {
		until = now.Add(time.Duration(seconds) * time.Second)
	} else if date, err := http.ParseTime(retryAfter); err == nil && date.After(now) {
		until = date
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if until.After(b.pausedUntil) {
		b.pausedUntil = until
	}
}
