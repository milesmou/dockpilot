package cron

import (
	"testing"
	"time"
)

func TestCronParseAndNext(t *testing.T) {
	base := time.Date(2026, 12, 25, 14, 22, 10, 0, time.UTC)

	s1, err := Parse("0 3 * * *")
	if err != nil {
		t.Fatalf("parse daily 3am: %v", err)
	}
	next1 := s1.Next(base)
	want1 := time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)
	if !next1.Equal(want1) {
		t.Fatalf("daily 3am next = %v, want %v", next1, want1)
	}

	s2, err := Parse("*/15 * * * *")
	if err != nil {
		t.Fatalf("parse */15: %v", err)
	}
	next2 := s2.Next(base)
	want2 := time.Date(2026, 12, 25, 14, 30, 0, 0, time.UTC)
	if !next2.Equal(want2) {
		t.Fatalf("*/15 next = %v, want %v", next2, want2)
	}

	s3, err := Parse("@every 10m")
	if err != nil {
		t.Fatalf("parse @every 10m: %v", err)
	}
	if !s3.Next(base).Equal(base.Add(10 * time.Minute)) {
		t.Fatalf("@every 10m unexpected next: %v", s3.Next(base))
	}

	if _, err := Parse("bad cron"); err == nil {
		t.Fatalf("expected error on invalid cron")
	}
}
