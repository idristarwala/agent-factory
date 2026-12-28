package engine

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

func nextScheduleTime(cronExpr string, intervalSec int, from time.Time) (time.Time, error) {
	from = from.UTC().Truncate(time.Minute).Add(time.Minute)
	if intervalSec > 0 {
		return from.Add(time.Duration(intervalSec)*time.Second - time.Minute).UTC(), nil
	}
	if strings.TrimSpace(cronExpr) == "" {
		return time.Time{}, fmt.Errorf("schedule needs cron or interval_seconds")
	}
	for i := 0; i < 366*24*60; i++ {
		candidate := from.Add(time.Duration(i) * time.Minute)
		ok, err := cronMatches(cronExpr, candidate)
		if err != nil {
			return time.Time{}, err
		}
		if ok {
			return candidate, nil
		}
	}
	return time.Time{}, fmt.Errorf("cron %q has no fire time in the next year", cronExpr)
}

func cronMatches(expr string, t time.Time) (bool, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return false, fmt.Errorf("cron must have 5 fields")
	}
	checks := []struct {
		field string
		value int
		min   int
		max   int
	}{
		{fields[0], t.Minute(), 0, 59},
		{fields[1], t.Hour(), 0, 23},
		{fields[2], t.Day(), 1, 31},
		{fields[3], int(t.Month()), 1, 12},
		{fields[4], int(t.Weekday()), 0, 6},
	}
	for _, check := range checks {
		ok, err := cronFieldMatches(check.field, check.value, check.min, check.max)
		if err != nil || !ok {
			return ok, err
		}
	}
	return true, nil
}

func cronFieldMatches(field string, value, min, max int) (bool, error) {
	if field == "*" {
		return true, nil
	}
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		step := 1
		base := part
		if left, right, ok := strings.Cut(part, "/"); ok {
			base = left
			n, err := strconv.Atoi(right)
			if err != nil || n <= 0 {
				return false, fmt.Errorf("invalid cron step %q", part)
			}
			step = n
		}
		start, end := min, max
		if base != "*" {
			if a, b, ok := strings.Cut(base, "-"); ok {
				var err error
				start, err = strconv.Atoi(a)
				if err != nil {
					return false, fmt.Errorf("invalid cron range %q", part)
				}
				end, err = strconv.Atoi(b)
				if err != nil {
					return false, fmt.Errorf("invalid cron range %q", part)
				}
			} else {
				n, err := strconv.Atoi(base)
				if err != nil {
					return false, fmt.Errorf("invalid cron value %q", part)
				}
				start, end = n, n
			}
		}
		if value < start || value > end {
			continue
		}
		if (value-start)%step == 0 {
			return true, nil
		}
	}
	return false, nil
}

func scheduleWindowKey(triggerID string, at time.Time, intervalSec int, cronExpr string) string {
	if intervalSec > 0 {
		slot := at.UTC().Unix() / int64(intervalSec)
		return fmt.Sprintf("schedule:%s:%d", triggerID, slot)
	}
	return fmt.Sprintf("schedule:%s:%s", triggerID, at.UTC().Format("2006-01-02T15:04"))
}
