package ratelimit

import (
	"testing"
	"time"
)

func TestBudgetDaily(t *testing.T) {
	now := time.Date(2026, 11, 28, 23, 59, 0, 0, time.UTC)
	b := NewBudget(2)
	b.now = func() time.Time { return now }
	for i := range 2 {
		if !b.Take() {
			t.Fatalf("request %d must pass", i+1)
		}
	}
	if b.Take() {
		t.Fatal("third request must be refused")
	}
	if b.Remaining() != 0 {
		t.Fatalf("remaining %d", b.Remaining())
	}
	now = now.Add(2 * time.Minute) // next UTC day
	if b.Remaining() != 2 || !b.Take() {
		t.Fatal("budget must reset at UTC midnight")
	}
}
