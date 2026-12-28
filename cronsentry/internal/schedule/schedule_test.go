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

func TestNextExpectFallBackSecondPass(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		cron    string
		zone    string
		from    time.Time
		wantUTC time.Time
	}{
		{
			name:    "Ljubljana every minute",
			cron:    "* * * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 10, 25, 1, 5, 0, 0, time.UTC), // second 02:05 CET
			wantUTC: time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC), // 03:00 CET
		},
		{
			name:    "Ljubljana every two minutes",
			cron:    "*/2 * * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 10, 25, 1, 5, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC),
		},
		{
			name:    "Ljubljana every five minutes",
			cron:    "*/5 * * * *",
			zone:    "Europe/Ljubljana",
			from:    time.Date(2026, 10, 25, 1, 5, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC),
		},
		{
			name:    "New York every minute",
			cron:    "* * * * *",
			zone:    "America/New_York",
			from:    time.Date(2026, 11, 1, 6, 5, 0, 0, time.UTC), // second 01:05 EST
			wantUTC: time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC), // 02:00 EST
		},
		{
			name:    "New York every two minutes",
			cron:    "*/2 * * * *",
			zone:    "America/New_York",
			from:    time.Date(2026, 11, 1, 6, 5, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC),
		},
		{
			name:    "New York every five minutes",
			cron:    "*/5 * * * *",
			zone:    "America/New_York",
			from:    time.Date(2026, 11, 1, 6, 5, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC),
		},
		{
			name:    "Lord Howe every minute",
			cron:    "* * * * *",
			zone:    "Australia/Lord_Howe",
			from:    time.Date(2026, 4, 4, 15, 5, 0, 0, time.UTC),  // second 01:35 +10:30
			wantUTC: time.Date(2026, 4, 4, 15, 30, 0, 0, time.UTC), // 02:00 +10:30
		},
		{
			name:    "Lord Howe every two minutes",
			cron:    "*/2 * * * *",
			zone:    "Australia/Lord_Howe",
			from:    time.Date(2026, 4, 4, 15, 5, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 4, 4, 15, 30, 0, 0, time.UTC),
		},
		{
			name:    "Lord Howe every five minutes",
			cron:    "*/5 * * * *",
			zone:    "Australia/Lord_Howe",
			from:    time.Date(2026, 4, 4, 15, 5, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 4, 4, 15, 30, 0, 0, time.UTC),
		},
		{
			name:    "Chatham every minute",
			cron:    "* * * * *",
			zone:    "Pacific/Chatham",
			from:    time.Date(2026, 4, 4, 14, 5, 0, 0, time.UTC), // second 02:50 +12:45
			wantUTC: time.Date(2026, 4, 4, 15, 0, 0, 0, time.UTC), // 03:45 +12:45
		},
		{
			name:    "Chatham every two minutes",
			cron:    "*/2 * * * *",
			zone:    "Pacific/Chatham",
			from:    time.Date(2026, 4, 4, 14, 5, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 4, 4, 15, 1, 0, 0, time.UTC), // 03:46 +12:45; */2 does not match 03:45
		},
		{
			name:    "Chatham every five minutes",
			cron:    "*/5 * * * *",
			zone:    "Pacific/Chatham",
			from:    time.Date(2026, 4, 4, 14, 5, 0, 0, time.UTC),
			wantUTC: time.Date(2026, 4, 4, 15, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := NextExpect(tc.cron, tc.zone, tc.from, false)
			if err != nil {
				t.Fatalf("NextExpect: %v", err)
			}
			if !got.Equal(tc.wantUTC) {
				t.Fatalf("got %s, want %s", got.Format(time.RFC3339), tc.wantUTC.Format(time.RFC3339))
			}
		})
	}
}

func TestNextExpectSpringForwardPartialGap(t *testing.T) {
	t.Parallel()

	lordHowe, err := time.LoadLocation("Australia/Lord_Howe")
	if err != nil {
		t.Fatal(err)
	}
	chatham, err := time.LoadLocation("Pacific/Chatham")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		cron    string
		zone    string
		from    time.Time
		wantUTC time.Time
	}{
		{
			name:    "Lord Howe 02:30 exists after 30 minute jump",
			cron:    "30 2 * * *",
			zone:    "Australia/Lord_Howe",
			from:    time.Date(2026, 10, 4, 1, 30, 0, 0, lordHowe),
			wantUTC: time.Date(2026, 10, 3, 15, 30, 0, 0, time.UTC),
		},
		{
			name:    "Lord Howe 02:45 exists after 30 minute jump",
			cron:    "45 2 * * *",
			zone:    "Australia/Lord_Howe",
			from:    time.Date(2026, 10, 4, 1, 45, 0, 0, lordHowe),
			wantUTC: time.Date(2026, 10, 3, 15, 45, 0, 0, time.UTC),
		},
		{
			name:    "Lord Howe 02:00 is inside the gap",
			cron:    "0 2 * * *",
			zone:    "Australia/Lord_Howe",
			from:    time.Date(2026, 10, 4, 1, 30, 0, 0, lordHowe),
			wantUTC: time.Date(2026, 10, 4, 15, 0, 0, 0, time.UTC), // next day 02:00 +11
		},
		{
			name:    "Lord Howe 02:15 is inside the gap",
			cron:    "15 2 * * *",
			zone:    "Australia/Lord_Howe",
			from:    time.Date(2026, 10, 4, 1, 45, 0, 0, lordHowe),
			wantUTC: time.Date(2026, 10, 4, 15, 15, 0, 0, time.UTC),
		},
		{
			name:    "Chatham 02:00 exists before the 02:45 gap",
			cron:    "0 2 * * *",
			zone:    "Pacific/Chatham",
			from:    time.Date(2026, 9, 27, 1, 45, 0, 0, chatham),
			wantUTC: time.Date(2026, 9, 26, 13, 15, 0, 0, time.UTC),
		},
		{
			name:    "Chatham 02:30 exists before the 02:45 gap",
			cron:    "30 2 * * *",
			zone:    "Pacific/Chatham",
			from:    time.Date(2026, 9, 27, 1, 45, 0, 0, chatham),
			wantUTC: time.Date(2026, 9, 26, 13, 45, 0, 0, time.UTC),
		},
		{
			name:    "Chatham 02:45 is inside the gap",
			cron:    "45 2 * * *",
			zone:    "Pacific/Chatham",
			from:    time.Date(2026, 9, 27, 1, 45, 0, 0, chatham),
			wantUTC: time.Date(2026, 9, 27, 13, 0, 0, 0, time.UTC), // next day 02:45 +13:45
		},
		{
			name:    "Chatham 03:00 is inside the gap",
			cron:    "0 3 * * *",
			zone:    "Pacific/Chatham",
			from:    time.Date(2026, 9, 27, 1, 45, 0, 0, chatham),
			wantUTC: time.Date(2026, 9, 27, 13, 15, 0, 0, time.UTC),
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := NextExpect(tc.cron, tc.zone, tc.from, false)
			if err != nil {
				t.Fatalf("NextExpect: %v", err)
			}
			if !got.Equal(tc.wantUTC) {
				t.Fatalf("got %s, want %s", got.In(mustLoc(t, tc.zone)).Format(time.RFC3339), tc.wantUTC.Format(time.RFC3339))
			}
		})
	}
}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}
