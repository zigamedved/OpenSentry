package schedule

import (
	"testing"
	"time"
)

func TestNormalize(t *testing.T) {
	t.Parallel()

	got, err := Normalize(" Europe/Ljubljana ")
	if err != nil || got != "Europe/Ljubljana" {
		t.Fatalf("Normalize trimmed = %q %v", got, err)
	}
	if _, err := Normalize("UTC"); err != nil {
		t.Fatalf("UTC: %v", err)
	}

	for _, name := range []string{"", "   ", "Local", "Not/AZone", "utc+2"} {
		if _, err := Normalize(name); err == nil {
			t.Fatalf("Normalize(%q) succeeded", name)
		}
	}
}

func TestNextExpectDST(t *testing.T) {
	t.Parallel()

	ljubljana, err := time.LoadLocation("Europe/Ljubljana")
	if err != nil {
		t.Fatal(err)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		cron    string
		zone    string
		from    time.Time
		incl    bool
		wantUTC time.Time
	}{
		{
			name:    "UTC default midnight stays UTC",
			cron:    "0 0 * * *",
			zone:    "UTC",
			from:    time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 3, 30, 0, 0, 0, 0, time.UTC),
		},
		{
			name:    "empty zone matches UTC",
			cron:    "0 0 * * *",
			zone:    "",
			from:    time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 3, 30, 0, 0, 0, 0, time.UTC),
		},
		{
			name:    "Ljubljana 02:00 is 00:00 UTC in summer",
			cron:    "0 2 * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
			incl:    true,
			wantUTC: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name:    "Ljubljana spring skip 02:00",
			cron:    "0 2 * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 3, 29, 1, 30, 0, 0, ljubljana),
			wantUTC: time.Date(2026, 3, 30, 0, 0, 0, 0, time.UTC),
		},
		{
			name:    "Ljubljana spring skip 02:30",
			cron:    "30 2 * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 3, 29, 1, 0, 0, 0, ljubljana),
			wantUTC: time.Date(2026, 3, 30, 0, 30, 0, 0, time.UTC),
		},
		{
			name:    "Ljubljana spring hourly jumps the gap",
			cron:    "0 * * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 3, 29, 1, 30, 0, 0, ljubljana),
			wantUTC: time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC),
		},
		{
			name:    "Ljubljana fall expects first 02:00",
			cron:    "0 2 * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 10, 25, 1, 30, 0, 0, ljubljana),
			wantUTC: time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC),
		},
		{
			name:    "Ljubljana fall after first 02:00 skips the repeat",
			cron:    "0 2 * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 10, 25, 0, 0, 1, 0, time.UTC),
			wantUTC: time.Date(2026, 10, 26, 1, 0, 0, 0, time.UTC),
		},
		{
			name:    "New York spring skip 02:00",
			cron:    "0 2 * * *",
			zone:    "America/New_York",
			from:    time.Date(2026, 3, 8, 1, 30, 0, 0, newYork),
			wantUTC: time.Date(2026, 3, 9, 6, 0, 0, 0, time.UTC),
		},
		{
			name:    "New York spring skip 02:30",
			cron:    "30 2 * * *",
			zone:    "America/New_York",
			from:    time.Date(2026, 3, 8, 1, 0, 0, 0, newYork),
			wantUTC: time.Date(2026, 3, 9, 6, 30, 0, 0, time.UTC),
		},
		{
			name:    "New York fall expects first 01:30",
			cron:    "30 1 * * *",
			zone:    "America/New_York",
			from:    time.Date(2026, 11, 1, 0, 30, 0, 0, newYork),
			wantUTC: time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC),
		},
		{
			name:    "New York fall after first 01:30 skips the repeat",
			cron:    "30 1 * * *",
			zone:    "America/New_York",
			from:    time.Date(2026, 11, 1, 5, 30, 1, 0, time.UTC),
			wantUTC: time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC),
		},
		{
			name:    "New York fall 02:00 is after the fold",
			cron:    "0 2 * * *",
			zone:    "America/New_York",
			from:    time.Date(2026, 11, 1, 0, 30, 0, 0, newYork),
			wantUTC: time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC),
		},
		{
			name:    "inclusive tick at the current second",
			cron:    "0 2 * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC),
			incl:    true,
			wantUTC: time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := NextExpect(tc.cron, tc.zone, tc.from, tc.incl)
			if err != nil {
				t.Fatalf("NextExpect: %v", err)
			}
			if !got.Equal(tc.wantUTC) {
				t.Fatalf("got %s, want %s", got.Format(time.RFC3339), tc.wantUTC.Format(time.RFC3339))
			}
			if got.Location() != time.UTC {
				t.Fatalf("location = %s, want UTC", got.Location())
			}
		})
	}
}

func TestNextExpectRejectsBadZone(t *testing.T) {
	t.Parallel()
	if _, err := NextExpect("0 0 * * *", "Not/AZone", time.Now(), true); err == nil {
		t.Fatal("expected error")
	}
}
