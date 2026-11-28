package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func TestLimiterBurstAndRefill(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	l := NewWithClock(20, time.Hour, c.now)
	for i := range 20 {
		if ok, _ := l.Allow("1.2.3.4"); !ok {
			t.Fatalf("request %d rejected", i)
		}
	}
	ok, wait := l.Allow("1.2.3.4")
	if ok {
		t.Fatal("21st request allowed")
	}
	if wait <= 0 || wait > 3*time.Minute+time.Second {
		t.Fatalf("unexpected wait %v", wait)
	}
	if ok, _ := l.Allow("5.6.7.8"); !ok {
		t.Fatal("other key must have its own bucket")
	}
	c.t = c.t.Add(3 * time.Minute)
	if ok, _ := l.Allow("1.2.3.4"); !ok {
		t.Fatal("token should refill after 3 minutes")
	}
	if ok, _ := l.Allow("1.2.3.4"); ok {
		t.Fatal("only one token should have refilled")
	}
}

func TestLimiterGC(t *testing.T) {
	c := &clock{t: time.Unix(0, 0)}
	l := NewWithClock(2, time.Minute, c.now)
	l.Allow("a")
	l.Allow("b")
	c.t = c.t.Add(2 * time.Hour)
	l.Allow("c")
	if n := l.Len(); n != 1 {
		t.Fatalf("expected stale buckets to be dropped, have %d", n)
	}
}

func TestGate(t *testing.T) {
	g := NewGate(2, 1)
	ctx := context.Background()
	if err := g.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := g.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if g.TryAcquire() {
		t.Fatal("third slot must not be free")
	}

	acquired := make(chan error, 1)
	go func() { acquired <- g.Acquire(ctx) }()
	// Wait until the goroutine is queued.
	deadline := time.Now().Add(time.Second)
	for {
		g.mu.Lock()
		w := g.waiting
		g.mu.Unlock()
		if w == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("waiter never queued")
		}
		time.Sleep(time.Millisecond)
	}
	if err := g.Acquire(ctx); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("want ErrQueueFull, got %v", err)
	}
	g.Release()
	if err := <-acquired; err != nil {
		t.Fatal(err)
	}

	cctx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if err := g.Acquire(cctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}
}
