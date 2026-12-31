package schedule

import (
	"testing"
	"time"
)

func TestParseAndNext(t *testing.T) {
	jakarta, tzName, err := LoadTimezone("Asia/Jakarta")
	if err != nil {
		t.Fatalf("LoadTimezone(Asia/Jakarta) failed: %v", err)
	}
	if tzName != "Asia/Jakarta" {
		t.Fatalf("unexpected tzName %q", tzName)
	}

	tests := []struct {
		name  string
		expr  string
		after time.Time
		loc   *time.Location
		want  time.Time
	}{
		{
			name:  "every 15 minutes",
			expr:  "*/15 * * * *",
			after: time.Date(2026, 12, 31, 10, 15, 0, 0, time.UTC),
			loc:   time.UTC,
			want:  time.Date(2026, 12, 31, 10, 30, 0, 0, time.UTC),
		},
		{
			name:  "daily at 02:30 WIB",
			expr:  "30 2 * * *",
			after: time.Date(2026, 12, 31, 10, 0, 0, 0, jakarta),
			loc:   jakarta,
			want:  time.Date(2027, 1, 1, 2, 30, 0, 0, jakarta),
		},
		{
			name:  "daily at 02:30 WIB before trigger",
			expr:  "30 2 * * *",
			after: time.Date(2026, 12, 31, 2, 29, 59, 0, jakarta),
			loc:   jakarta,
			want:  time.Date(2026, 12, 31, 2, 30, 0, 0, jakarta),
		},
		{
			name:  "weekly monday at 06:00",
			expr:  "0 6 * * MON",
			after: time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC), // Thursday
			loc:   time.UTC,
			want:  time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC), // Monday
		},
		{
			name:  "sunday as 7",
			expr:  "0 0 * * 7",
			after: time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC), // Thursday
			loc:   time.UTC,
			want:  time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC), // Sunday
		},
		{
			name:  "shorthand @hourly",
			expr:  "@hourly",
			after: time.Date(2026, 12, 31, 14, 5, 0, 0, time.UTC),
			loc:   time.UTC,
			want:  time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC),
		},
		{
			name:  "every 6 hours at minute 15",
			expr:  "15 */6 * * *",
			after: time.Date(2026, 12, 31, 6, 15, 0, 0, time.UTC),
			loc:   time.UTC,
			want:  time.Date(2026, 12, 31, 12, 15, 0, 0, time.UTC),
		},
		{
			name:  "named month range",
			expr:  "0 0 1 JAN,JUL *",
			after: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			loc:   time.UTC,
			want:  time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sched, err := Parse(tc.expr)
			if err != nil {
				t.Fatalf("Parse(%q) unexpected error: %v", tc.expr, err)
			}
			got, err := sched.Next(tc.after, tc.loc)
			if err != nil {
				t.Fatalf("Next() unexpected error: %v", err)
			}
			if !got.Equal(tc.want) {
				t.Fatalf("Next() = %s, want %s", got.Format(time.RFC3339), tc.want.Format(time.RFC3339))
			}
		})
	}
}

func TestNextN(t *testing.T) {
	sched, err := Parse("0 */4 * * *")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	base := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)
	runs, err := sched.NextN(base, time.UTC, 3)
	if err != nil {
		t.Fatalf("NextN failed: %v", err)
	}
	if len(runs) != 3 {
		t.Fatalf("len = %d, want 3", len(runs))
	}
	wantHours := []int{4, 8, 12}
	for i, h := range wantHours {
		if runs[i].Hour() != h {
			t.Fatalf("run[%d] = %s, want hour %d", i, runs[i], h)
		}
	}
}

func TestParseErrors(t *testing.T) {
	invalid := []string{
		"",
		"* * * *",
		"* * * * * *",
		"60 * * * *",
		"* 24 * * *",
		"* * 0 * *",
		"* * 32 * *",
		"* * * 13 *",
		"* * * * 8",
		"*/0 * * * *",
		"10-5 * * * *",
		"foo * * * *",
	}
	for _, expr := range invalid {
		if _, err := Parse(expr); err == nil {
			t.Errorf("Parse(%q) expected error, got nil", expr)
		}
	}

	if _, _, err := LoadTimezone("Not/A_Zone"); err == nil {
		t.Error("expected error for invalid timezone")
	}
	if _, _, err := LoadTimezone("Local"); err == nil {
		t.Error("expected error for Local timezone")
	}
}

func TestImpossibleDate(t *testing.T) {
	sched, err := Parse("0 0 31 2 *")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if _, err := sched.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC); err == nil {
		t.Fatal("expected error for impossible date Feb 31")
	}
}
