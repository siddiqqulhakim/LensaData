package schedule

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

// CronSchedule represents a parsed 5-field standard cron expression:
// minute (0-59), hour (0-23), day-of-month (1-31), month (1-12), day-of-week (0-6, Sun=0).
type CronSchedule struct {
	Raw          string
	minutes      uint64 // bits 0..59
	hours        uint32 // bits 0..23
	doms         uint32 // bits 1..31
	months       uint16 // bits 1..12
	dows         uint8  // bits 0..6 (Sun=0..Sat=6)
	domWildcard  bool
	dowWildcard  bool
}

var monthNames = map[string]int{
	"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
	"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
}

var dowNames = map[string]int{
	"SUN": 0, "MON": 1, "TUE": 2, "WED": 3, "THU": 4, "FRI": 5, "SAT": 6,
}

var shorthandCron = map[string]string{
	"@hourly":   "0 * * * *",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@weekly":   "0 0 * * 0",
	"@monthly":  "0 0 1 * *",
}

// Parse parses a standard 5-field cron expression or common @shorthand.
func Parse(expr string) (*CronSchedule, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, errors.New("cron expression is required")
	}
	if mapped, ok := shorthandCron[strings.ToLower(trimmed)]; ok {
		trimmed = mapped
	}
	fields := strings.Fields(trimmed)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron expression must have 5 fields (minute hour day-of-month month day-of-week), got %d", len(fields))
	}

	mins, _, err := parseField(fields[0], 0, 59, nil, false)
	if err != nil {
		return nil, fmt.Errorf("minute field %q: %w", fields[0], err)
	}
	hrs, _, err := parseField(fields[1], 0, 23, nil, false)
	if err != nil {
		return nil, fmt.Errorf("hour field %q: %w", fields[1], err)
	}
	doms, domWild, err := parseField(fields[2], 1, 31, nil, false)
	if err != nil {
		return nil, fmt.Errorf("day-of-month field %q: %w", fields[2], err)
	}
	months, _, err := parseField(fields[3], 1, 12, monthNames, false)
	if err != nil {
		return nil, fmt.Errorf("month field %q: %w", fields[3], err)
	}
	dows, dowWild, err := parseField(fields[4], 0, 6, dowNames, true)
	if err != nil {
		return nil, fmt.Errorf("day-of-week field %q: %w", fields[4], err)
	}

	return &CronSchedule{
		Raw:         strings.Join(fields, " "),
		minutes:     mins,
		hours:       uint32(hrs),
		doms:        uint32(doms),
		months:      uint16(months),
		dows:        uint8(dows),
		domWildcard: domWild,
		dowWildcard: dowWild,
	}, nil
}

// LoadTimezone validates and loads an IANA timezone name (defaults empty to UTC).
func LoadTimezone(tz string) (*time.Location, string, error) {
	name := strings.TrimSpace(tz)
	if name == "" {
		name = "UTC"
	}
	if strings.EqualFold(name, "local") {
		return nil, "", errors.New("timezone must be an explicit IANA timezone (e.g. Asia/Jakarta or UTC), not Local")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, "", fmt.Errorf("invalid timezone %q: %w", name, err)
	}
	return loc, name, nil
}

// Next returns the next scheduled instant strictly after `after` in `loc`.
func (c *CronSchedule) Next(after time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	// Start at the next whole minute strictly after `after`.
	t := after.In(loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)

	for !t.After(limit) {
		// 1. Month match
		if !c.matchMonth(int(t.Month())) {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
			continue
		}
		// 2. Day match (Vixie cron DOM/DOW semantics)
		if !c.matchDay(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
			continue
		}
		// 3. Hour match
		if !c.matchHour(t.Hour()) {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc)
			continue
		}
		// 4. Minute match
		if !c.matchMinute(t.Minute()) {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}
	return time.Time{}, fmt.Errorf("no matching schedule occurrence within 5 years for %q", c.Raw)
}

// NextN returns the next `count` scheduled instants strictly after `after` in `loc`.
func (c *CronSchedule) NextN(after time.Time, loc *time.Location, count int) ([]time.Time, error) {
	if count <= 0 {
		return []time.Time{}, nil
	}
	out := make([]time.Time, 0, count)
	cur := after
	for i := 0; i < count; i++ {
		next, err := c.Next(cur, loc)
		if err != nil {
			return nil, err
		}
		out = append(out, next)
		cur = next
	}
	return out, nil
}

func (c *CronSchedule) matchMonth(m int) bool  { return c.months&(1<<uint(m)) != 0 }
func (c *CronSchedule) matchHour(h int) bool   { return c.hours&(1<<uint(h)) != 0 }
func (c *CronSchedule) matchMinute(m int) bool { return c.minutes&(1<<uint(m)) != 0 }

func (c *CronSchedule) matchDay(t time.Time) bool {
	domMatch := c.doms&(1<<uint(t.Day())) != 0
	dowMatch := c.dows&(1<<uint(t.Weekday())) != 0
	if c.domWildcard && c.dowWildcard {
		return true
	}
	if c.domWildcard {
		return dowMatch
	}
	if c.dowWildcard {
		return domMatch
	}
	return domMatch || dowMatch
}

func parseField(field string, minVal, maxVal int, names map[string]int, allowSevenAsZero bool) (uint64, bool, error) {
	isWildcard := field == "*"
	var mask uint64
	parts := strings.Split(field, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, false, errors.New("empty list item")
		}
		step := 1
		rangeExpr := part
		if strings.Contains(part, "/") {
			pieces := strings.Split(part, "/")
			if len(pieces) != 2 || pieces[1] == "" {
				return 0, false, fmt.Errorf("invalid step syntax %q", part)
			}
			s, err := strconv.Atoi(pieces[1])
			if err != nil || s <= 0 {
				return 0, false, fmt.Errorf("step must be a positive integer in %q", part)
			}
			step = s
			rangeExpr = pieces[0]
		}

		var start, end int
		if rangeExpr == "*" {
			start, end = minVal, maxVal
		} else if strings.Contains(rangeExpr, "-") {
			bounds := strings.Split(rangeExpr, "-")
			if len(bounds) != 2 {
				return 0, false, fmt.Errorf("invalid range %q", rangeExpr)
			}
			var err error
			start, err = parseAtom(bounds[0], minVal, maxVal, names, allowSevenAsZero)
			if err != nil {
				return 0, false, err
			}
			end, err = parseAtom(bounds[1], minVal, maxVal, names, allowSevenAsZero)
			if err != nil {
				return 0, false, err
			}
			// Allow e.g. FRI-SUN (5-0 or 5-7) in day-of-week by normalizing end=0 when written as 7.
			if allowSevenAsZero && strings.TrimSpace(bounds[1]) == "7" {
				end = 7
			}
			if start > end {
				return 0, false, fmt.Errorf("range start %d exceeds end %d in %q", start, end, rangeExpr)
			}
		} else {
			v, err := parseAtom(rangeExpr, minVal, maxVal, names, allowSevenAsZero)
			if err != nil {
				return 0, false, err
			}
			start = v
			if strings.Contains(part, "/") {
				end = maxVal
			} else {
				end = v
			}
		}

		for v := start; v <= end; v += step {
			bit := v
			if allowSevenAsZero && bit == 7 {
				bit = 0
			}
			if bit < minVal || bit > maxVal {
				return 0, false, fmt.Errorf("value %d out of range [%d,%d]", v, minVal, maxVal)
			}
			mask |= 1 << uint(bit)
		}
	}
	if mask == 0 {
		return 0, false, errors.New("field matched no values")
	}
	return mask, isWildcard, nil
}

func parseAtom(raw string, minVal, maxVal int, names map[string]int, allowSevenAsZero bool) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("empty value")
	}
	if names != nil {
		if v, ok := names[strings.ToUpper(s)]; ok {
			return v, nil
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", raw)
	}
	if allowSevenAsZero && v == 7 {
		return 0, nil
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("value %d out of range [%d,%d]", v, minVal, maxVal)
	}
	return v, nil
}
