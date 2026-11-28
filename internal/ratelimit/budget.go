package ratelimit

import (
	"sync"
	"time"
)

// Budget is a global number of requests per UTC day.
type Budget struct {
	mu    sync.Mutex
	limit int
	day   string
	used  int
	now   func() time.Time
}

// NewBudget allows limit requests per UTC day.
func NewBudget(limit int) *Budget {
	return &Budget{limit: limit, now: time.Now}
}

func (b *Budget) roll() {
	if d := b.now().UTC().Format(time.DateOnly); d != b.day {
		b.day, b.used = d, 0
	}
}

// Take spends one request. It returns false when today's budget is spent.
func (b *Budget) Take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll()
	if b.used >= b.limit {
		return false
	}
	b.used++
	return true
}

// Remaining returns how many requests are left today.
func (b *Budget) Remaining() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll()
	return b.limit - b.used
}

// Limit returns the daily limit.
func (b *Budget) Limit() int { return b.limit }
