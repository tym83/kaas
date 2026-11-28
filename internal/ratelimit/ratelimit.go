// Package ratelimit provides an in-memory per-key token bucket and a
// bounded concurrency gate with a waiting queue.
package ratelimit

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Limiter is a per-key token bucket. Each key starts with Capacity tokens
// and regains Capacity tokens per Window, continuously.
type Limiter struct {
	capacity float64
	rate     float64 // tokens per second
	now      func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
	lastGC  time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// New returns a limiter allowing capacity events per window per key.
func New(capacity int, window time.Duration) *Limiter {
	return NewWithClock(capacity, window, time.Now)
}

// NewWithClock is New with an injectable clock for tests.
func NewWithClock(capacity int, window time.Duration, now func() time.Time) *Limiter {
	return &Limiter{
		capacity: float64(capacity),
		rate:     float64(capacity) / window.Seconds(),
		now:      now,
		buckets:  map[string]*bucket{},
		lastGC:   now(),
	}
}

// Allow consumes one token for key. When the bucket is empty it returns
// false and the time until the next token is available.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.gc(now)
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.capacity, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.capacity, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
	return false, wait
}

// gc drops buckets that are full again; they carry no state.
func (l *Limiter) gc(now time.Time) {
	if now.Sub(l.lastGC) < time.Minute {
		return
	}
	l.lastGC = now
	for k, b := range l.buckets {
		if b.tokens+now.Sub(b.last).Seconds()*l.rate >= l.capacity {
			delete(l.buckets, k)
		}
	}
}

// Len returns the number of tracked keys.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// ErrQueueFull is returned when too many callers already wait for a slot.
var ErrQueueFull = errors.New("ratelimit: queue full")

// Gate allows at most Slots concurrent holders and at most Queue waiters.
type Gate struct {
	slots   chan struct{}
	mu      sync.Mutex
	waiting int
	queue   int
}

// NewGate returns a gate with the given number of slots and queue length.
func NewGate(slots, queue int) *Gate {
	return &Gate{slots: make(chan struct{}, slots), queue: queue}
}

// TryAcquire takes a slot without waiting.
func (g *Gate) TryAcquire() bool {
	select {
	case g.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

// Acquire waits for a slot until ctx is done. It fails fast with
// ErrQueueFull when the queue is already at capacity.
func (g *Gate) Acquire(ctx context.Context) error {
	if g.TryAcquire() {
		return nil
	}
	g.mu.Lock()
	if g.waiting >= g.queue {
		g.mu.Unlock()
		return ErrQueueFull
	}
	g.waiting++
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.waiting--
		g.mu.Unlock()
	}()
	select {
	case g.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release frees a slot taken by Acquire or TryAcquire.
func (g *Gate) Release() { <-g.slots }
