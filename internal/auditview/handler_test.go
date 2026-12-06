package auditview

import (
	"testing"
	"time"
)

func TestDayRangeValid(t *testing.T) {
	cases := []struct {
		name     string
		from, to string
	}{
		{"both", "2026-03-09", "2026-03-11"},
		{"trimmed", " 2026-03-09 ", " 2026-03-11 "},
		{"same day", "2026-03-10", "2026-03-10"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, err := dayRange(tc.from, tc.to)
			if err != nil {
				t.Fatal(err)
			}
			wantStart, _ := time.ParseInLocation("2006-01-02", "2026-03-09", time.Local)
			wantEnd, _ := time.ParseInLocation("2006-01-02", "2026-03-11", time.Local)
			if tc.name == "same day" {
				wantStart, _ = time.ParseInLocation("2006-01-02", "2026-03-10", time.Local)
				wantEnd = wantStart
			}
			if start != wantStart.Unix() {
				t.Fatalf("start = %d, want %d", start, wantStart.Unix())
			}
			// [起, 止) 的止是结束日的次日零点。
			if end != wantEnd.AddDate(0, 0, 1).Unix() {
				t.Fatalf("end = %d, want %d", end, wantEnd.AddDate(0, 0, 1).Unix())
			}
		})
	}
}

func TestDayRangeEmptyMeansNoLimit(t *testing.T) {
	start, end, err := dayRange("", "")
	if err != nil {
		t.Fatal(err)
	}
	if start != 0 || end != 0 {
		t.Fatalf("empty range = %d,%d, want 0,0", start, end)
	}
}

func TestDayRangeRejectsInvalid(t *testing.T) {
	cases := []struct {
		name     string
		from, to string
	}{
		{"bad month", "2026-13-40", ""},
		{"bad day", "2026-02-30", ""},
		{"not a date", "yesterday", ""},
		{"bad to", "", "2026-02-30"},
		{"reversed", "2026-03-11", "2026-03-09"},
		{"reversed by one day", "2026-03-10", "2026-03-09"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := dayRange(tc.from, tc.to); err == nil {
				t.Fatalf("dayRange(%q, %q) accepted an invalid range", tc.from, tc.to)
			}
		})
	}
}
