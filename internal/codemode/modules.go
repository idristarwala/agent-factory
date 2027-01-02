package codemode

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"regexp/syntax"
	"strconv"
	"strings"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

const (
	maxModuleText    = 1 << 20
	maxRegexPattern  = 512
	maxRegexProgram  = 2000
	regexBytesPerOp  = 16
	moduleBytesPerOp = 64
	jsonByteCharge   = 8
	maxJSONDepth     = maxValueDepth
)

type starlarkFunc = func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error)

func builtinModule(name string, members map[string]starlarkFunc, constants starlark.StringDict) starlark.Value {
	dict := starlark.StringDict{}
	for key, fn := range members {
		dict[key] = starlark.NewBuiltin(name+"."+key, fn)
	}
	for key, value := range constants {
		dict[key] = value
	}
	return &starlarkstruct.Module{Name: name, Members: dict}
}

// pureModules are the modules every script gets besides stats and pattern.
// They compute on the data passed in and reach no file, network, or clock.
func pureModules(s *evalState) starlark.StringDict {
	return starlark.StringDict{
		"math": builtinModule("math", map[string]starlarkFunc{
			"log": mathLog, "pow": mathPow, "round": mathRound, "abs": mathAbs,
			"exp": mathUnary(math.Exp), "sqrt": mathUnary(math.Sqrt),
			"floor": mathToInt(math.Floor), "ceil": mathToInt(math.Ceil),
		}, starlark.StringDict{"pi": starlark.Float(math.Pi), "e": starlark.Float(math.E)}),
		"time": builtinModule("time", map[string]starlarkFunc{
			"parse_time": s.timeParse, "days_between": timeDaysBetween, "add_days": timeAddDays,
			"day_of_week": timeDayOfWeek, "week_of_year": timeWeekOfYear,
		}, nil),
		"json": builtinModule("json", map[string]starlarkFunc{"encode": s.jsonEncode, "decode": s.jsonDecode}, nil),
		"re": builtinModule("re", map[string]starlarkFunc{
			"match": s.regexFind(true), "search": s.regexFind(false), "findall": s.regexFindAll, "sub": s.regexSub,
		}, nil),
	}
}

// chargeWork bills steps for work the interpreter cannot see, before doing it.
func (s *evalState) chargeWork(steps int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if steps < 1 {
		steps = 1
	}
	if s.maxChargedSteps > 0 && steps > s.maxChargedSteps-s.stepsCharged {
		return fmt.Errorf("code_mode exceeded %d steps", s.maxChargedSteps)
	}
	s.stepsCharged += steps
	return nil
}

func (s *evalState) remainingWork() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maxChargedSteps <= 0 {
		return HardMaxSteps
	}
	return s.maxChargedSteps - s.stepsCharged
}

func finite(name string, x float64) (starlark.Value, error) {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil, fmt.Errorf("%s: result is not a finite number", name)
	}
	return starlark.Float(x), nil
}

func mathUnary(fn func(float64) float64) starlarkFunc {
	return func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		x, err := oneFloat(b, args, kwargs)
		if err != nil {
			return nil, err
		}
		return finite(b.Name(), fn(x))
	}
}

func mathToInt(fn func(float64) float64) starlarkFunc {
	return func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var x starlark.Value
		if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &x); err != nil {
			return nil, err
		}
		if i, ok := x.(starlark.Int); ok {
			return i, nil
		}
		f, err := starlarkFloat(x)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", b.Name(), err)
		}
		return starlark.NumberToInt(starlark.Float(fn(f)))
	}
}

func oneFloat(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (float64, error) {
	var v starlark.Value
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &v); err != nil {
		return 0, err
	}
	x, err := starlarkFloat(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", b.Name(), err)
	}
	return x, nil
}

func mathLog(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var xv, basev starlark.Value
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "x", &xv, "base?", &basev); err != nil {
		return nil, err
	}
	x, err := starlarkFloat(xv)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	if x <= 0 {
		return nil, fmt.Errorf("%s: x must be positive", b.Name())
	}
	if basev == nil || basev == starlark.None {
		return finite(b.Name(), math.Log(x))
	}
	base, err := starlarkFloat(basev)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	if base <= 0 || base == 1 {
		return nil, fmt.Errorf("%s: base must be positive and not 1", b.Name())
	}
	switch base {
	case 2:
		return finite(b.Name(), math.Log2(x))
	case 10:
		return finite(b.Name(), math.Log10(x))
	}
	return finite(b.Name(), math.Log(x)/math.Log(base))
}

func mathPow(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var xv, yv starlark.Value
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 2, &xv, &yv); err != nil {
		return nil, err
	}
	x, err := starlarkFloat(xv)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	y, err := starlarkFloat(yv)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	return finite(b.Name(), math.Pow(x, y))
}

func mathAbs(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x starlark.Value
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &x); err != nil {
		return nil, err
	}
	if i, ok := x.(starlark.Int); ok {
		if i.Sign() < 0 {
			return starlark.MakeInt(0).Sub(i), nil
		}
		return i, nil
	}
	f, err := starlarkFloat(x)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	return finite(b.Name(), math.Abs(f))
}

// mathRound follows Python: a half rounds to even, and no digits gives an int.
func mathRound(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x, digits starlark.Value
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "x", &x, "ndigits?", &digits); err != nil {
		return nil, err
	}
	f, err := starlarkFloat(x)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	if digits == nil || digits == starlark.None {
		if i, ok := x.(starlark.Int); ok {
			return i, nil
		}
		return starlark.NumberToInt(starlark.Float(math.RoundToEven(f)))
	}
	n, err := starlark.AsInt32(digits)
	if err != nil || n < 0 || n > 15 {
		return nil, fmt.Errorf("%s: ndigits must be an integer from 0 to 15", b.Name())
	}
	out, err := strconv.ParseFloat(strconv.FormatFloat(f, 'f', n, 64), 64)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	return finite(b.Name(), out)
}

// timeLayouts are the unambiguous forms parsed without a format. A date such as
// 03/04/2026 needs an explicit format because its meaning depends on the writer.
var timeLayouts = []string{
	time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05Z07:00",
	"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02", "2006/01/02",
}

var strftimeParts = map[byte]string{
	'Y': "2006", 'y': "06", 'm': "01", 'd': "02", 'H': "15", 'I': "03", 'M': "04", 'S': "05",
	'p': "PM", 'b': "Jan", 'B': "January", 'a': "Mon", 'A': "Monday", 'j': "002", 'z': "-0700", '%': "%",
}

func strftimeLayout(format string) (string, error) {
	if len(format) > 64 {
		return "", fmt.Errorf("format is longer than 64 bytes")
	}
	var out strings.Builder
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			// Go layouts give digits and letters such as "1" or "Jan" a meaning.
			if c := format[i]; c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' && c != 'T' && c != 'Z' || c >= 'a' && c <= 'z' || c == '_' {
				return "", fmt.Errorf("format may hold only %% codes and separators")
			}
			out.WriteByte(format[i])
			continue
		}
		i++
		if i >= len(format) {
			return "", fmt.Errorf("format ends with %%")
		}
		part, ok := strftimeParts[format[i]]
		if !ok {
			return "", fmt.Errorf("format code %%%c is not supported", format[i])
		}
		out.WriteString(part)
	}
	return out.String(), nil
}

func parseTimestamp(text, format string) (time.Time, error) {
	text = strings.TrimSpace(text)
	if len(text) > 64 {
		return time.Time{}, fmt.Errorf("date is longer than 64 bytes")
	}
	if format != "" {
		layout, err := strftimeLayout(format)
		if err != nil {
			return time.Time{}, err
		}
		t, err := time.Parse(layout, text)
		if err != nil {
			return time.Time{}, fmt.Errorf("%q does not match format %q", text, format)
		}
		return t, nil
	}
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, text); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a date such as 2026-01-31 or 2026-01-31T08:00:00Z; pass a format for other forms", text)
}

// timeArg accepts a date string or the object parse_time returned.
func timeArg(v starlark.Value) (time.Time, error) {
	if d, ok := v.(*starlark.Dict); ok {
		iso, found, err := d.Get(starlark.String("iso"))
		if err != nil || !found {
			return time.Time{}, fmt.Errorf("expected a date string or a parse_time result")
		}
		v = iso
	}
	text, ok := starlark.AsString(v)
	if !ok {
		return time.Time{}, fmt.Errorf("expected a date string or a parse_time result, got %s", v.Type())
	}
	return parseTimestamp(text, "")
}

func (s *evalState) timeParse(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var text, format string
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "text", &text, "format?", &format); err != nil {
		return nil, err
	}
	t, err := parseTimestamp(text, format)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	if err := s.accountBytes(8 * rowByteCharge); err != nil {
		return nil, err
	}
	return toStarlark(map[string]any{
		"iso": t.Format(time.RFC3339Nano), "date": t.Format(time.DateOnly), "unix": t.Unix(),
		"year": t.Year(), "month": int(t.Month()), "day": t.Day(),
		"hour": t.Hour(), "minute": t.Minute(), "second": t.Second(),
	})
}

// timeDaysBetween returns end minus start in days, with a fraction for times.
func timeDaysBetween(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var start, end starlark.Value
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "start", &start, "end", &end); err != nil {
		return nil, err
	}
	from, err := timeArg(start)
	if err != nil {
		return nil, fmt.Errorf("%s: start: %w", b.Name(), err)
	}
	to, err := timeArg(end)
	if err != nil {
		return nil, fmt.Errorf("%s: end: %w", b.Name(), err)
	}
	// Seconds, not Sub: a Duration saturates after 292 years.
	seconds := float64(to.Unix()-from.Unix()) + float64(to.Nanosecond()-from.Nanosecond())/1e9
	return starlark.Float(seconds / 86400), nil
}

func timeAddDays(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var date starlark.Value
	var days int
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "date", &date, "days", &days); err != nil {
		return nil, err
	}
	t, err := timeArg(date)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	if days > 4_000_000 || days < -4_000_000 {
		return nil, fmt.Errorf("%s: days is out of range", b.Name())
	}
	t = t.AddDate(0, 0, days)
	if t.Year() < 1 || t.Year() > 9999 {
		return nil, fmt.Errorf("%s: the result is outside years 1 to 9999", b.Name())
	}
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0 && t.Location() == time.UTC {
		return starlark.String(t.Format(time.DateOnly)), nil
	}
	return starlark.String(t.Format(time.RFC3339Nano)), nil
}

func timePart(part func(time.Time) int) starlarkFunc {
	return func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var date starlark.Value
		if err := starlark.UnpackArgs(b.Name(), args, kwargs, "date", &date); err != nil {
			return nil, err
		}
		t, err := timeArg(date)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", b.Name(), err)
		}
		return starlark.MakeInt(part(t)), nil
	}
}

var (
	// timeDayOfWeek counts from Monday as 0, as Python's weekday does.
	timeDayOfWeek  = timePart(func(t time.Time) int { return (int(t.Weekday()) + 6) % 7 })
	timeWeekOfYear = timePart(func(t time.Time) int { _, week := t.ISOWeek(); return week })
)

func (s *evalState) jsonEncode(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var v starlark.Value
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &v); err != nil {
		return nil, err
	}
	conv := newConverter(s.maxAlloc)
	limit := conv.remaining
	value, err := conv.convert(v, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	used := limit - conv.remaining
	if err := s.chargeWork(used / moduleBytesPerOp); err != nil {
		return nil, err
	}
	if err := s.accountBytes(used); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	if err := s.accountBytes(len(raw)); err != nil {
		return nil, err
	}
	return starlark.String(raw), nil
}

func (s *evalState) jsonDecode(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var text string
	if err := starlark.UnpackPositionalArgs(b.Name(), args, kwargs, 1, &text); err != nil {
		return nil, err
	}
	if len(text) > maxModuleText {
		return nil, fmt.Errorf("%s: input exceeds %d bytes", b.Name(), maxModuleText)
	}
	if err := s.chargeWork(len(text) / moduleBytesPerOp); err != nil {
		return nil, err
	}
	// Decoded values are larger than their text, so bill the expansion up front.
	if err := s.accountBytes(len(text) * jsonByteCharge); err != nil {
		return nil, err
	}
	if jsonDepth(text) > maxJSONDepth {
		return nil, fmt.Errorf("%s: input is nested more than %d levels deep", b.Name(), maxJSONDepth)
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s: unexpected text after the JSON value", b.Name())
	}
	return toStarlark(value)
}

func jsonDepth(text string) int {
	depth, deepest, quoted := 0, 0, false
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '[' || c == '{':
			depth++
			deepest = max(deepest, depth)
		case c == ']' || c == '}':
			depth--
		}
	}
	return deepest
}

// compileRegex returns a linear-time RE2 expression and its program size.
// Counted repeats multiply, so the size is checked before they are expanded.
func (s *evalState) compileRegex(name, pattern string) (*regexp.Regexp, int, error) {
	if len(pattern) > maxRegexPattern {
		return nil, 0, fmt.Errorf("%s: pattern exceeds %d bytes", name, maxRegexPattern)
	}
	if hit, ok := s.regexes[pattern]; ok {
		return hit.re, hit.size, nil
	}
	tree, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", name, err)
	}
	size := regexSize(tree)
	if size > maxRegexProgram {
		return nil, 0, fmt.Errorf("%s: pattern expands to more than %d steps", name, maxRegexProgram)
	}
	if err := s.chargeWork(size); err != nil {
		return nil, 0, err
	}
	if err := s.accountBytes(size * rowByteCharge); err != nil {
		return nil, 0, err
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", name, err)
	}
	if s.regexes == nil {
		s.regexes = map[string]compiledRegex{}
	}
	s.regexes[pattern] = compiledRegex{re: re, size: size}
	return re, size, nil
}

type compiledRegex struct {
	re   *regexp.Regexp
	size int
}

func regexSize(re *syntax.Regexp) int {
	size := 1 + len(re.Rune)/16
	if re.Op == syntax.OpLiteral {
		size = 1 + len(re.Rune)
	}
	for _, sub := range re.Sub {
		size = min(size+regexSize(sub), math.MaxInt32)
	}
	if re.Op == syntax.OpRepeat {
		size *= max(re.Min, re.Max, 1)
	}
	return min(size, math.MaxInt32)
}

// prepareRegex compiles the pattern and returns the step cost of one scan.
func (s *evalState) prepareRegex(name, pattern, text string) (*regexp.Regexp, int, error) {
	if len(text) > maxModuleText {
		return nil, 0, fmt.Errorf("%s: text exceeds %d bytes", name, maxModuleText)
	}
	re, size, err := s.compileRegex(name, pattern)
	if err != nil {
		return nil, 0, err
	}
	return re, 1 + len(text)*size/regexBytesPerOp, nil
}

func (s *evalState) regexFind(anchored bool) starlarkFunc {
	return func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var pattern, text string
		if err := starlark.UnpackArgs(b.Name(), args, kwargs, "pattern", &pattern, "text", &text); err != nil {
			return nil, err
		}
		if anchored {
			// Check the bare pattern first so that "a)(b" cannot close the group.
			if _, err := syntax.Parse(pattern, syntax.Perl); err != nil {
				return nil, fmt.Errorf("%s: %w", b.Name(), err)
			}
			pattern = `\A(?:` + pattern + `)`
		}
		re, cost, err := s.prepareRegex(b.Name(), pattern, text)
		if err != nil {
			return nil, err
		}
		if err := s.chargeWork(cost); err != nil {
			return nil, err
		}
		loc := re.FindStringSubmatchIndex(text)
		if loc == nil {
			return starlark.None, nil
		}
		groups := make([]any, 0, len(loc)/2-1)
		size := rowByteCharge + loc[1] - loc[0]
		for i := 2; i < len(loc); i += 2 {
			groups = append(groups, regexGroup(text, loc, i/2))
			size += rowByteCharge + loc[i+1] - loc[i]
		}
		if err := s.accountBytes(size); err != nil {
			return nil, err
		}
		return toStarlark(map[string]any{"text": text[loc[0]:loc[1]], "groups": groups, "start": loc[0], "end": loc[1]})
	}
}

func regexGroup(text string, loc []int, group int) any {
	if loc[2*group] < 0 {
		return nil
	}
	return text[loc[2*group]:loc[2*group+1]]
}

// allMatches finds every match. Each match may rescan the rest of the text, so
// the number of matches is capped by the steps left before the search starts.
func (s *evalState) allMatches(name, pattern, text string) (*regexp.Regexp, [][]int, error) {
	re, cost, err := s.prepareRegex(name, pattern, text)
	if err != nil {
		return nil, nil, err
	}
	affordable := s.remainingWork() / cost
	locs := [][]int{}
	if affordable > 0 {
		locs = re.FindAllStringSubmatchIndex(text, affordable)
	}
	if err := s.chargeWork(cost * (len(locs) + 1)); err != nil {
		return nil, nil, err
	}
	return re, locs, nil
}

// regexFindAll follows Python: whole matches without groups, the group when
// there is one, and a list of groups when there are several.
func (s *evalState) regexFindAll(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var pattern, text string
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "pattern", &pattern, "text", &text); err != nil {
		return nil, err
	}
	re, locs, err := s.allMatches(b.Name(), pattern, text)
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(locs))
	for _, loc := range locs {
		if err := s.accountBytes(rowByteCharge*(1+re.NumSubexp()) + loc[1] - loc[0]); err != nil {
			return nil, err
		}
		switch re.NumSubexp() {
		case 0:
			out = append(out, regexGroup(text, loc, 0))
		case 1:
			out = append(out, regexGroup(text, loc, 1))
		default:
			groups := make([]any, 0, re.NumSubexp())
			for g := 1; g <= re.NumSubexp(); g++ {
				groups = append(groups, regexGroup(text, loc, g))
			}
			out = append(out, groups)
		}
	}
	return toStarlark(out)
}

// regexSub replaces every match. The replacement may use \1 to \9 and \\.
func (s *evalState) regexSub(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var pattern, repl, text string
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "pattern", &pattern, "repl", &repl, "text", &text); err != nil {
		return nil, err
	}
	re, locs, err := s.allMatches(b.Name(), pattern, text)
	if err != nil {
		return nil, err
	}
	var out strings.Builder
	billed := 0
	last := 0
	for _, loc := range locs {
		out.WriteString(text[last:loc[0]])
		for i := 0; i < len(repl); i++ {
			if repl[i] != '\\' || i+1 == len(repl) {
				out.WriteByte(repl[i])
				continue
			}
			i++
			switch c := repl[i]; {
			case c >= '1' && c <= '9':
				group := int(c - '0')
				if group > re.NumSubexp() {
					return nil, fmt.Errorf("%s: replacement uses group %d, which the pattern does not have", b.Name(), group)
				}
				if loc[2*group] >= 0 {
					out.WriteString(text[loc[2*group]:loc[2*group+1]])
				}
			case c == '\\':
				out.WriteByte('\\')
			default:
				return nil, fmt.Errorf("%s: replacement escape \\%c is not supported", b.Name(), c)
			}
			if err := s.accountBytes(out.Len() - billed); err != nil {
				return nil, err
			}
			billed = out.Len()
		}
		if err := s.accountBytes(out.Len() - billed); err != nil {
			return nil, err
		}
		billed = out.Len()
		last = loc[1]
	}
	if err := s.accountBytes(out.Len() - billed + len(text) - last); err != nil {
		return nil, err
	}
	out.WriteString(text[last:])
	return starlark.String(out.String()), nil
}
