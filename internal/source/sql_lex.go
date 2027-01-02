package source

import (
	"fmt"
	"strings"
	"unicode"
)

type sqlDialect int

const (
	dialectSQLite sqlDialect = iota
	dialectPostgres
)

// ReadOnlySQL refuses mutating or multi-statement queries using SQLite quoting.
func ReadOnlySQL(query string) error {
	return ReadOnlySQLDialect(query, dialectSQLite)
}

// ReadOnlySQLPostgres refuses mutating queries using PostgreSQL quoting.
func ReadOnlySQLPostgres(query string) error {
	return ReadOnlySQLDialect(query, dialectPostgres)
}

// ReadOnlySQLDialect lexes one database's quoting rules. Comment markers,
// semicolons, and keywords inside literals or quoted names are ignored.
// An unclosed quote is refused.
func ReadOnlySQLDialect(query string, dialect sqlDialect) error {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return fmt.Errorf("query is required")
	}
	stripped, err := stripSQLCommentsDialect(trimmed, dialect)
	if err != nil {
		return err
	}
	code, err := sqlCodeMaskDialect(stripped, dialect)
	if err != nil {
		return err
	}
	if strings.Contains(code, ";") {
		rest := strings.TrimSpace(strings.TrimRight(code, ";"))
		if strings.Contains(rest, ";") {
			return fmt.Errorf("multiple SQL statements are refused")
		}
		code = rest
	}
	first := firstSQLKeyword(code)
	if first != "select" && first != "with" {
		return fmt.Errorf("SQL sources may only run SELECT or WITH queries")
	}
	lower := strings.ToLower(code)
	for _, word := range forbiddenSQL {
		if containsSQLWord(lower, word) {
			return fmt.Errorf("SQL sources refuse %s", word)
		}
	}
	return nil
}

func stripSQLComments(query string) string {
	out, err := stripSQLCommentsDialect(query, dialectSQLite)
	if err != nil {
		return query
	}
	return out
}

func stripSQLCommentsDialect(query string, dialect sqlDialect) (string, error) {
	var b strings.Builder
	i := 0
	for i < len(query) {
		end, ok, err := skipSQLLiteral(query, i, dialect)
		if err != nil {
			return "", err
		}
		if ok {
			b.WriteString(query[i:end])
			i = end
			continue
		}
		if i+1 < len(query) && query[i] == '-' && query[i+1] == '-' {
			i += 2
			for i < len(query) && query[i] != '\n' {
				i++
			}
			continue
		}
		if i+1 < len(query) && query[i] == '/' && query[i+1] == '*' {
			i += 2
			for i+1 < len(query) && !(query[i] == '*' && query[i+1] == '/') {
				i++
			}
			if i+1 < len(query) {
				i += 2
			} else {
				i = len(query)
			}
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(query[i])
		i++
	}
	return b.String(), nil
}

func sqlCodeMaskDialect(query string, dialect sqlDialect) (string, error) {
	out := []byte(query)
	i := 0
	for i < len(query) {
		end, ok, err := skipSQLLiteral(query, i, dialect)
		if err != nil {
			return "", err
		}
		if !ok {
			i++
			continue
		}
		for j := i; j < end && j < len(out); j++ {
			out[j] = ' '
		}
		i = end
	}
	return string(out), nil
}

func skipSQLLiteral(query string, i int, dialect sqlDialect) (int, bool, error) {
	if i >= len(query) {
		return i, false, nil
	}
	switch query[i] {
	case '\'':
		end, closed := skipQuoted(query, i, '\'', dialect == dialectPostgres && isEscapeStringPrefix(query, i))
		if !closed {
			return len(query), true, fmt.Errorf("SQL quote is not closed")
		}
		return end, true, nil
	case '"':
		end, closed := skipQuoted(query, i, '"', false)
		if !closed {
			return len(query), true, fmt.Errorf("SQL quote is not closed")
		}
		return end, true, nil
	case '`':
		if dialect != dialectSQLite {
			return i, false, nil
		}
		end, closed := skipQuoted(query, i, '`', false)
		if !closed {
			return len(query), true, fmt.Errorf("SQL quote is not closed")
		}
		return end, true, nil
	case '[':
		if dialect != dialectSQLite {
			return i, false, nil
		}
		j := i + 1
		for j < len(query) {
			if query[j] == ']' {
				return j + 1, true, nil
			}
			j++
		}
		return len(query), true, fmt.Errorf("SQL quote is not closed")
	case '$':
		if dialect != dialectPostgres {
			return i, false, nil
		}
		tag, next, ok := dollarQuoteTag(query, i)
		if !ok {
			return i, false, nil
		}
		close := "$" + tag + "$"
		idx := strings.Index(query[next:], close)
		if idx < 0 {
			return len(query), true, fmt.Errorf("SQL quote is not closed")
		}
		return next + idx + len(close), true, nil
	}
	return i, false, nil
}

func skipQuoted(query string, i int, quote byte, backslash bool) (int, bool) {
	j := i + 1
	for j < len(query) {
		if backslash && query[j] == '\\' {
			j += 2
			continue
		}
		if query[j] == quote {
			if j+1 < len(query) && query[j+1] == quote {
				j += 2
				continue
			}
			return j + 1, true
		}
		j++
	}
	return len(query), false
}

func isEscapeStringPrefix(query string, quoteAt int) bool {
	if quoteAt == 0 {
		return false
	}
	prev := quoteAt - 1
	if query[prev] != 'E' && query[prev] != 'e' {
		return false
	}
	if prev == 0 {
		return true
	}
	return !isSQLIdent(rune(query[prev-1]))
}

func dollarQuoteTag(query string, i int) (string, int, bool) {
	if i >= len(query) || query[i] != '$' {
		return "", i, false
	}
	j := i + 1
	for j < len(query) && (unicode.IsLetter(rune(query[j])) || unicode.IsDigit(rune(query[j])) || query[j] == '_') {
		j++
	}
	if j < len(query) && query[j] == '$' {
		return query[i+1 : j], j + 1, true
	}
	return "", i, false
}
