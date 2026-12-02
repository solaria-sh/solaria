package cron

import (
	"strings"
	"testing"
	"time"
)

func TestParseErrors(t *testing.T) {
	for expr, want := range map[string]string{
		"@daily":            "shortcuts such as @daily",
		"0 9 * *":           "want 5 fields",
		"0 0 9 * * 1":       "want 5 fields",
		"60 * * * *":        "minute \"60\": 60 is outside 0-59",
		"* 24 * * *":        "hour \"24\": 24 is outside 0-23",
		"* * 0 * *":         "day of month \"0\": 0 is outside 1-31",
		"* * * JAN *":       "isn't a number",
		"* * * * MON":       "isn't a number",
		"* * L * *":         "isn't a number",
		"* * * * 1#2":       "isn't a number",
		"* * ? * *":         "isn't a number",
		"*/0 * * * *":       "step \"0\" must be a positive number",
		"* 17-9 * * *":      "range 17-9 runs backwards",
		"* * * * 8":         "8 is outside 0-7",
		"0,30 9-18 * * 1-5": "",
	} {
		_, err := Parse(expr)
		switch {
		case want == "" && err != nil:
			t.Errorf("Parse(%q): %v", expr, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("Parse(%q) = %v, want an error with %q", expr, err, want)
		}
	}
}

func TestNext(t *testing.T) {
	sp, _ := time.LoadLocation("America/Sao_Paulo") // UTC-3, no DST
	kolkata, _ := time.LoadLocation("Asia/Kolkata") // UTC+5:30
	// A Friday, 18:45 in São Paulo.
	from := time.Date(2026, 12, 4, 21, 45, 0, 0, time.UTC)
	for _, tc := range []struct {
		expr string
		loc  *time.Location
		want string
	}{
		{"0,30 9-18 * * 1-5", sp, "2026-12-07T09:00:00-03:00"}, // past 18:30 on Friday: Monday 09:00
		{"*/15 * * * *", sp, "2026-12-04T19:00:00-03:00"},
		{"0 9 * * 0", sp, "2026-12-06T09:00:00-03:00"},
		{"0 9 * * 7", sp, "2026-12-06T09:00:00-03:00"},        // 7 is Sunday too
		{"0 9 1 * 1", sp, "2026-12-07T09:00:00-03:00"},        // day of month or day of week
		{"0 9 25 12 *", sp, "2026-12-25T09:00:00-03:00"},      // * in day of week: day of month only
		{"30 10 * * *", kolkata, "2026-12-05T10:30:00+05:30"}, // a half-hour offset
		{"0 0 29 2 *", time.UTC, "2028-02-29T00:00:00Z"},      // the next leap day
		{"0 12 31 4 *", time.UTC, "0001-01-01T00:00:00Z"},     // never: April has 30 days
		{"5 4 * * *", time.UTC, "2026-12-05T04:05:00Z"},
	} {
		s, err := Parse(tc.expr)
		if err != nil {
			t.Fatalf("Parse(%q): %v", tc.expr, err)
		}
		if got := s.Next(from, tc.loc).Format(time.RFC3339); got != tc.want {
			t.Errorf("Next(%q in %s) = %s, want %s", tc.expr, tc.loc, got, tc.want)
		}
	}
}
