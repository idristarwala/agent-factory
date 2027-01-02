package engine

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

func nextScheduleTime(cronExpr string, intervalSec int, from time.Time) (time.Time, error) {
	from = from.UTC()
	if intervalSec > 0 {
		unix := from.Unix()
		slot := (unix/int64(intervalSec) + 1) * int64(intervalSec)
		next := time.Unix(slot, 0).UTC()
		if !next.After(from) {
			next = next.Add(time.Duration(intervalSec) * time.Second)
		}
		return next, nil
	}
	if strings.TrimSpace(cronExpr) == "" {
		return time.Time{}, fmt.Errorf("schedule needs cron or interval_seconds")
	}
	if err := validateCron(cronExpr); err != nil {
		return time.Time{}, err
	}
	start := from.Truncate(time.Minute).Add(time.Minute)
	for i := 0; i < 366*24*60; i++ {
		candidate := start.Add(time.Duration(i) * time.Minute)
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

func validateCron(expr string) error {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return fmt.Errorf("cron must have 5 fields")
	}
	bounds := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	for i, field := range fields {
		if i == 4 {
			field = normalizeDOW(field)
		}
		if err := validateCronField(field, bounds[i][0], bounds[i][1]); err != nil {
			return err
		}
	}
	return nil
}

func validateCronField(field string, min, max int) error {
	if field == "*" {
		return nil
	}
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		base := part
		if left, right, ok := strings.Cut(part, "/"); ok {
			base = left
			n, err := strconv.Atoi(right)
			if err != nil || n <= 0 {
				return fmt.Errorf("invalid cron step %q", part)
			}
		}
		if base == "*" {
			continue
		}
		start, end := min, max
		if a, b, ok := strings.Cut(base, "-"); ok {
			var err error
			start, err = strconv.Atoi(a)
			if err != nil {
				return fmt.Errorf("invalid cron range %q", part)
			}
			end, err = strconv.Atoi(b)
			if err != nil {
				return fmt.Errorf("invalid cron range %q", part)
			}
		} else {
			n, err := strconv.Atoi(base)
			if err != nil {
				return fmt.Errorf("invalid cron value %q", part)
			}
			start, end = n, n
		}
		if start < min || end > max || start > end {
			return fmt.Errorf("cron value %q out of bounds %d-%d", part, min, max)
		}
	}
	return nil
}

func cronMatches(expr string, t time.Time) (bool, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return false, fmt.Errorf("cron must have 5 fields")
	}
	minuteOK, err := cronFieldMatches(fields[0], t.Minute(), 0, 59)
	if err != nil || !minuteOK {
		return minuteOK, err
	}
	hourOK, err := cronFieldMatches(fields[1], t.Hour(), 0, 23)
	if err != nil || !hourOK {
		return hourOK, err
	}
	monthOK, err := cronFieldMatches(fields[3], int(t.Month()), 1, 12)
	if err != nil || !monthOK {
		return monthOK, err
	}
	domStar := fields[2] == "*"
	dowStar := fields[4] == "*"
	domOK, err := cronFieldMatches(fields[2], t.Day(), 1, 31)
	if err != nil {
		return false, err
	}
	dowOK, err := dowMatches(fields[4], t.Weekday())
	if err != nil {
		return false, err
	}
	switch {
	case domStar && dowStar:
		return true, nil
	case !domStar && !dowStar:
		return domOK || dowOK, nil
	case !domStar:
		return domOK, nil
	default:
		return dowOK, nil
	}
}

// normalizeDOW lets a range start on Sunday written as 7, so 7-2 reads as 0-2.
func normalizeDOW(field string) string {
	parts := strings.Split(field, ",")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if rest, ok := strings.CutPrefix(part, "7-"); ok && !strings.HasPrefix(rest, "7") {
			part = "0-" + rest
		}
		parts[i] = part
	}
	return strings.Join(parts, ",")
}

// dowMatches checks Sunday as both 0 and 7, the two numbers cron accepts for it.
func dowMatches(field string, day time.Weekday) (bool, error) {
	field = normalizeDOW(field)
	ok, err := cronFieldMatches(field, int(day), 0, 6)
	if err != nil || ok || day != time.Sunday {
		return ok, err
	}
	return cronFieldMatches(field, 7, 0, 6)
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
