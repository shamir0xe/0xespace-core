package ratelimit

import (
	"testing"
	"time"
)

func TestLimiterPerKey(t *testing.T) {
	now := time.Unix(0, 0)
	l := PerMinute(3)
	l.now = func() time.Time { return now }

	for i := range 3 {
		if !l.Allow("a") {
			t.Fatalf("request %d should be allowed", i+1)
		}
	}
	if l.Allow("a") {
		t.Fatal("4th request in the same instant should be rejected")
	}
	if !l.Allow("b") {
		t.Fatal("another key has its own budget")
	}

	now = now.Add(20 * time.Second) // 3/min refills one token every 20s
	if !l.Allow("a") {
		t.Fatal("a token should have been refilled")
	}
}

func TestLimiterSweepsIdleVisitors(t *testing.T) {
	now := time.Unix(0, 0)
	l := PerMinute(1)
	l.now = func() time.Time { return now }

	l.Allow("a")
	now = now.Add(2 * sweepEvery)
	l.Allow("b")
	if _, ok := l.visitors["a"]; ok {
		t.Fatal("idle visitor should have been swept")
	}
}
