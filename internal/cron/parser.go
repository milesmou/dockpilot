package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule represents a parsed 5-field cron expression or interval (@every, @hourly, @daily, @weekly).
type Schedule struct {
	Raw      string
	Interval time.Duration // non-zero for @every
	Minute   [60]bool
	Hour     [24]bool
	DOM      [32]bool
	Month    [13]bool
	DOW      [7]bool
}

// Parse parses standard 5-field cron expressions (`min hour dom month dow`) as well as
// `@hourly`, `@daily`, `@weekly`, and `@every <duration>` (e.g. `@every 10m`).
func Parse(expr string) (*Schedule, error) {
	raw := strings.TrimSpace(expr)
	if raw == "" {
		return nil, fmt.Errorf("cron schedule cannot be empty")
	}

	switch strings.ToLower(raw) {
	case "@hourly":
		raw = "0 * * * *"
	case "@daily", "@midnight":
		raw = "0 0 * * *"
	case "@weekly":
		raw = "0 0 * * 0"
	}

	if strings.HasPrefix(strings.ToLower(raw), "@every ") {
		durStr := strings.TrimSpace(raw[7:])
		d, err := time.ParseDuration(durStr)
		if err != nil || d < time.Minute {
			return nil, fmt.Errorf("invalid @every interval %q (minimum 1m)", durStr)
		}
		return &Schedule{Raw: expr, Interval: d}, nil
	}

	fields := strings.Fields(raw)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron expression %q must have 5 fields (minute hour dom month dow) or @daily/@hourly/@every", expr)
	}

	s := &Schedule{Raw: expr}
	if err := parseField(fields[0], 0, 59, s.Minute[:]); err != nil {
		return nil, fmt.Errorf("minute field: %w", err)
	}
	if err := parseField(fields[1], 0, 23, s.Hour[:]); err != nil {
		return nil, fmt.Errorf("hour field: %w", err)
	}
	if err := parseField(fields[2], 1, 31, s.DOM[:]); err != nil {
		return nil, fmt.Errorf("day-of-month field: %w", err)
	}
	if err := parseField(fields[3], 1, 12, s.Month[:]); err != nil {
		return nil, fmt.Errorf("month field: %w", err)
	}
	if err := parseField(fields[4], 0, 6, s.DOW[:]); err != nil {
		return nil, fmt.Errorf("day-of-week field: %w", err)
	}
	return s, nil
}

// Next returns the next execution time strictly after `from`.
func (s *Schedule) Next(from time.Time) time.Time {
	if s.Interval > 0 {
		return from.Add(s.Interval).Truncate(time.Second)
	}
	t := from.Truncate(time.Minute).Add(time.Minute)
	// Search up to 4 years ahead
	limit := t.Add(4 * 366 * 24 * time.Hour)
	for t.Before(limit) {
		if !s.Month[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !s.DOM[t.Day()] || !s.DOW[int(t.Weekday())] {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !s.Hour[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if !s.Minute[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

func parseField(field string, minVal, maxVal int, bits []bool) error {
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return fmt.Errorf("empty segment in %q", field)
		}
		step := 1
		rangePart := part
		if idx := strings.Index(part, "/"); idx >= 0 {
			rangePart = part[:idx]
			st, err := strconv.Atoi(part[idx+1:])
			if err != nil || st <= 0 {
				return fmt.Errorf("invalid step in %q", part)
			}
			step = st
		}

		start, end := minVal, maxVal
		if rangePart == "*" || rangePart == "" {
			start, end = minVal, maxVal
		} else if dash := strings.Index(rangePart, "-"); dash >= 0 {
			a, err1 := strconv.Atoi(rangePart[:dash])
			b, err2 := strconv.Atoi(rangePart[dash+1:])
			if err1 != nil || err2 != nil {
				return fmt.Errorf("invalid range %q", part)
			}
			// Allow 7 as Sunday alias for DOW
			if maxVal == 6 && b == 7 {
				b = 6
				bits[0] = true
			}
			start, end = a, b
		} else {
			v, err := strconv.Atoi(rangePart)
			if err != nil {
				return fmt.Errorf("invalid number %q", part)
			}
			if maxVal == 6 && v == 7 {
				v = 0
			}
			start, end = v, v
		}

		if start < minVal || end > maxVal || start > end {
			return fmt.Errorf("value out of bounds [%d..%d] in %q", minVal, maxVal, part)
		}
		for i := start; i <= end; i += step {
			bits[i] = true
		}
	}
	return nil
}
