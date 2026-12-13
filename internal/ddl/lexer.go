package ddl

import (
	"strings"
	"unicode"
)

type tokenKind int

const (
	tokWord tokenKind = iota
	tokIdent
	tokString
	tokSymbol
	tokSemi
	tokLParen
	tokRParen
	tokComma
	tokDot
)

type token struct {
	kind  tokenKind
	value string
	upper string
	line  int
}

type commentLine struct {
	line int
	text string
}

type lexResult struct {
	statements [][]token
	comments   []commentLine
}

// lexSQL tokenizes a SQL migration file into semicolon-delimited statements and comments.
// It stops reading once a down-migration marker comment is encountered.
func lexSQL(src string) lexResult {
	var res lexResult
	var cur []token

	n := len(src)
	i := 0
	line := 1

	flush := func() {
		if len(cur) > 0 {
			res.statements = append(res.statements, cur)
			cur = nil
		}
	}

	for i < n {
		ch := src[i]

		if ch == '\n' {
			line++
			i++
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\f' {
			i++
			continue
		}

		if ch == '-' && i+1 < n && src[i+1] == '-' {
			start := i + 2
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			text := strings.TrimSpace(src[start:i])
			if isDownMarker(text) {
				flush()
				return res
			}
			res.comments = append(res.comments, commentLine{line: line, text: text})
			continue
		}

		if ch == '#' {
			start := i + 1
			i++
			for i < n && src[i] != '\n' {
				i++
			}
			text := strings.TrimSpace(src[start:i])
			res.comments = append(res.comments, commentLine{line: line, text: text})
			continue
		}

		if ch == '/' && i+1 < n && src[i+1] == '*' {
			startLine := line
			start := i + 2
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if src[i] == '\n' {
					line++
					i++
					continue
				}
				if src[i] == '/' && i+1 < n && src[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			end := i
			if end >= 2 && src[end-2] == '*' && src[end-1] == '/' {
				end -= 2
			}
			text := strings.TrimSpace(src[start:end])
			res.comments = append(res.comments, commentLine{line: startLine, text: text})
			continue
		}

		// Consume PostgreSQL dollar-quoted bodies as single tokens so semicolons inside functions do not split statements.
		if ch == '$' {
			if tag, ok := matchDollarTag(src[i:]); ok {
				startLine := line
				i += len(tag)
				bodyStart := i
				for i < n {
					if strings.HasPrefix(src[i:], tag) {
						val := src[bodyStart:i]
						i += len(tag)
						cur = append(cur, token{kind: tokString, value: val, line: startLine})
						break
					}
					if src[i] == '\n' {
						line++
					}
					i++
				}
				continue
			}
		}

		if ch == '\'' {
			startLine := line
			i++
			var sb strings.Builder
			for i < n {
				if src[i] == '\n' {
					line++
				}
				if src[i] == '\\' && i+1 < n {
					sb.WriteByte(src[i+1])
					i += 2
					continue
				}
				if src[i] == '\'' {
					if i+1 < n && src[i+1] == '\'' {
						sb.WriteByte('\'')
						i += 2
						continue
					}
					i++
					break
				}
				sb.WriteByte(src[i])
				i++
			}
			cur = append(cur, token{kind: tokString, value: sb.String(), line: startLine})
			continue
		}

		if ch == '"' || ch == '`' {
			quote := ch
			startLine := line
			i++
			var sb strings.Builder
			for i < n {
				if src[i] == '\n' {
					line++
				}
				if src[i] == quote {
					if i+1 < n && src[i+1] == quote {
						sb.WriteByte(quote)
						i += 2
						continue
					}
					i++
					break
				}
				sb.WriteByte(src[i])
				i++
			}
			val := sb.String()
			cur = append(cur, token{kind: tokIdent, value: val, upper: strings.ToUpper(val), line: startLine})
			continue
		}

		if ch == '[' {
			startLine := line
			i++
			start := i
			for i < n && src[i] != ']' {
				if src[i] == '\n' {
					line++
				}
				i++
			}
			val := src[start:i]
			if i < n && src[i] == ']' {
				i++
			}
			cur = append(cur, token{kind: tokIdent, value: val, upper: strings.ToUpper(val), line: startLine})
			continue
		}

		switch ch {
		case ';':
			flush()
			i++
			continue
		case '(':
			cur = append(cur, token{kind: tokLParen, value: "(", upper: "(", line: line})
			i++
			continue
		case ')':
			cur = append(cur, token{kind: tokRParen, value: ")", upper: ")", line: line})
			i++
			continue
		case ',':
			cur = append(cur, token{kind: tokComma, value: ",", upper: ",", line: line})
			i++
			continue
		case '.':
			cur = append(cur, token{kind: tokDot, value: ".", upper: ".", line: line})
			i++
			continue
		}

		if isWordStart(ch) {
			start := i
			for i < n && isWordPart(src[i]) {
				i++
			}
			val := src[start:i]
			up := strings.ToUpper(val)
			// Only treat GO as a T-SQL batch separator when it starts a new statement so column names like "go" remain valid.
			if up == "GO" && len(cur) == 0 {
				continue
			}
			cur = append(cur, token{kind: tokWord, value: val, upper: up, line: line})
			continue
		}

		cur = append(cur, token{kind: tokSymbol, value: string(ch), upper: string(ch), line: line})
		i++
	}

	flush()
	return res
}

func matchDollarTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	if s[1] == '$' {
		return "$$", true
	}
	for j := 1; j < len(s) && j <= 32; j++ {
		c := s[j]
		if c == '$' {
			return s[:j+1], true
		}
		if !(unicode.IsLetter(rune(c)) || unicode.IsDigit(rune(c)) || c == '_') {
			return "", false
		}
	}
	return "", false
}

func isWordStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '@'
}

func isWordPart(b byte) bool {
	return isWordStart(b) || b == '$'
}

func isDownMarker(text string) bool {
	low := strings.ToLower(strings.TrimSpace(text))
	switch low {
	case "+goose down", "+migrate down", "migrate:down", "down", "down migration":
		return true
	}
	return strings.HasPrefix(low, "+goose down ") ||
		strings.HasPrefix(low, "+migrate down ") ||
		strings.HasPrefix(low, "migrate:down ")
}
