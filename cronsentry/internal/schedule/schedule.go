package schedule

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/adhocore/gronx"
)

// DefaultTimezone is stored on jobs that omit a zone. Existing jobs keep
// the previous UTC evaluation.
const DefaultTimezone = "UTC"

const invalidTimezone = "Invalid timezone: use an IANA name such as Europe/Ljubljana"

// Normalize validates an IANA time zone name. Empty strings, "Local", and
// unknown names are rejected. time.LoadLocation("") returns UTC, so empty
// must be checked before that call.
func Normalize(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, "Local") {
		return "", fmt.Errorf("%s", invalidTimezone)
	}
	if _, err := time.LoadLocation(name); err != nil {
		return "", fmt.Errorf("%s", invalidTimezone)
	}
	return name, nil
}

// Location loads a job time zone. An empty stored value is treated as UTC so
// rows written before the column existed keep the old behavior.
func Location(name string) (*time.Location, error) {
	if strings.TrimSpace(name) == "" {
		name = DefaultTimezone
	}
	normalized, err := Normalize(name)
	if err != nil {
		return nil, err
	}
	return time.LoadLocation(normalized)
}

// NextExpect returns the next cron tick in the job's time zone as a UTC instant.
//
// DST semantics:
//   - Spring forward: a local time that does not exist is skipped. The next
//     real occurrence of the schedule is used, so the checker does not expect
//     a ping during the gap and does not raise a false miss.
//   - Fall back: a local time that occurs twice is expected once, at the first
//     occurrence. After that instant, the following match is the next day (or
//     the next distinct tick), never the second copy of the same local time,
//     so one missed run cannot produce two alerts.
func NextExpect(cron, timezone string, from time.Time, inclRefTime bool) (time.Time, error) {
	loc, err := Location(timezone)
	if err != nil {
		return time.Time{}, err
	}
	if !gronx.IsValid(cron) {
		return time.Time{}, fmt.Errorf("invalid CRON schedule")
	}

	localFrom := from.In(loc)
	next, err := gronx.NextTickAfter(cron, localFrom, inclRefTime)
	if err != nil {
		return time.Time{}, err
	}
	next = next.In(loc)

	next, err = skipMissingLocalTime(cron, loc, next)
	if err != nil {
		return time.Time{}, err
	}
	next, err = preferFirstRepeatedTime(cron, loc, localFrom, next, inclRefTime)
	if err != nil {
		return time.Time{}, err
	}
	return next.UTC(), nil
}

func skipMissingLocalTime(cron string, loc *time.Location, next time.Time) (time.Time, error) {
	for i := 0; i < 8; i++ {
		if localTimeExists(next, loc) {
			return next, nil
		}
		advanced, err := gronx.NextTickAfter(cron, next, false)
		if err != nil {
			return time.Time{}, err
		}
		if !advanced.After(next) {
			return time.Time{}, fmt.Errorf("schedule did not move forward")
		}
		next = advanced.In(loc)
	}
	return time.Time{}, fmt.Errorf("could not find a real local tick")
}

func preferFirstRepeatedTime(cron string, loc *time.Location, from, next time.Time, inclRefTime bool) (time.Time, error) {
	for i := 0; i < 8; i++ {
		first := firstOccurrence(next, loc)
		if first.Equal(next) {
			return next, nil
		}
		// next is the second copy of a repeated local time.
		if first.After(from) || (inclRefTime && first.Equal(from.Truncate(time.Second))) {
			return first, nil
		}
		advanced, err := gronx.NextTickAfter(cron, next, false)
		if err != nil {
			return time.Time{}, err
		}
		if !advanced.After(next) {
			return time.Time{}, fmt.Errorf("schedule did not move forward")
		}
		next = advanced.In(loc)
	}
	return time.Time{}, fmt.Errorf("could not resolve repeated local tick")
}

func localTimeExists(t time.Time, loc *time.Location) bool {
	local := t.In(loc)
	rebuilt := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), local.Minute(), local.Second(), 0, loc)
	return rebuilt.Hour() == local.Hour() && rebuilt.Minute() == local.Minute() && rebuilt.Second() == local.Second() && rebuilt.Day() == local.Day()
}

func firstOccurrence(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	wall := local.Format("2006-01-02 15:04:05")
	first := local
	for minutes := 1; minutes <= 180; minutes++ {
		candidate := local.Add(-time.Duration(minutes) * time.Minute)
		if candidate.In(loc).Format("2006-01-02 15:04:05") == wall {
			first = candidate
		}
	}
	return first
}
