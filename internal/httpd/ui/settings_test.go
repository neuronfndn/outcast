package ui

import (
	"testing"
	"time"
)

func TestSince(t *testing.T) {
	now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		-time.Hour:           "just now", // clocks differ
		59 * time.Second:     "just now",
		time.Minute:          "1 minute ago",
		119 * time.Minute:    "1 hour ago",
		47 * time.Hour:       "1 day ago",
		29 * 24 * time.Hour:  "29 days ago",
		400 * 24 * time.Hour: "on 15 Apr 2025",
	} {
		if got := since(now.Add(-d), now); got != want {
			t.Errorf("%s: got %q, want %q", d, got, want)
		}
	}
}
