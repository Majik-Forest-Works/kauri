package humanize

import (
	"testing"
	"time"
)

func TestAgo(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	tests := map[time.Duration]string{
		10 * time.Second: "just now",
		12 * time.Minute: "12m ago",
		3 * time.Hour:    "3h ago",
		47 * time.Hour:   "47h ago",
		72 * time.Hour:   "3d ago",
	}
	for d, want := range tests {
		if got := Ago(now.Add(-d), now); got != want {
			t.Errorf("Ago(-%v) = %q, want %q", d, got, want)
		}
	}
	if got := Ago(time.Time{}, now); got != "never" {
		t.Errorf("Ago(zero) = %q", got)
	}
}

func TestDuration(t *testing.T) {
	tests := map[time.Duration]string{
		850 * time.Millisecond:  "850ms",
		4234 * time.Millisecond: "4.2s",
		65 * time.Second:        "1m5s",
	}
	for d, want := range tests {
		if got := Duration(d); got != want {
			t.Errorf("Duration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestBytes(t *testing.T) {
	tests := map[int64]string{
		0:             "0 B",
		980:           "980 B",
		1500:          "1.5 kB",
		412_300_000:   "412.3 MB",
		1_234_000_000: "1.2 GB",
	}
	for n, want := range tests {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
}
