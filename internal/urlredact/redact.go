package urlredact

import (
	"strings"
	"unicode"
)

// RedactURL removes credentials from a URL-like string while preserving local
// paths that merely contain '@'. Scheme URLs keep scheme/host/port/path;
// scp-style remotes keep host:path.
func RedactURL(raw string) string {
	if raw == "" {
		return ""
	}
	if i := strings.Index(raw, "://"); i >= 0 {
		prefix := raw[:i+3]
		rest := raw[i+3:]
		cut := len(rest)
		if j := strings.IndexAny(rest, "/?#"); j >= 0 {
			cut = j
		}
		authority, tail := rest[:cut], rest[cut:]
		if at := strings.LastIndexByte(authority, '@'); at >= 0 {
			authority = authority[at+1:]
		}
		return prefix + authority + tail
	}
	if looksLikeLocalPath(raw) {
		return raw
	}
	at := strings.LastIndexByte(raw, '@')
	if at <= 0 {
		return raw
	}
	if strings.ContainsAny(raw[:at], `/\`) {
		return raw
	}
	if !strings.Contains(raw[at+1:], ":") {
		return raw
	}
	return raw[at+1:]
}

func looksLikeLocalPath(s string) bool {
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") ||
		strings.HasPrefix(s, `.\`) || strings.HasPrefix(s, `..\`) {
		return true
	}
	if hasDrivePrefix(s) {
		return true
	}
	if strings.HasPrefix(strings.ToLower(s), "file:") {
		return true
	}
	return false
}

func hasDrivePrefix(s string) bool {
	if len(s) < 3 {
		return false
	}
	c := s[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return false
	}
	return s[1] == ':' && (s[2] == '/' || s[2] == '\\')
}

// RedactText replaces embedded credential-bearing URLs and scp-style remotes in
// logs and error text.
func RedactText(text string) string {
	if !strings.Contains(text, "@") && !strings.Contains(text, "://") {
		return text
	}
	var b strings.Builder
	start := 0
	flush := func(end int) {
		if end > start {
			token := text[start:end]
			if strings.ContainsAny(token, "@:") {
				b.WriteString(RedactURL(token))
			} else {
				b.WriteString(token)
			}
		}
	}
	for i, r := range text {
		if tokenDelimiter(r) {
			flush(i)
			b.WriteRune(r)
			start = i + len(string(r))
		}
	}
	flush(len(text))
	return b.String()
}

func tokenDelimiter(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '"', '\'', '`', '<', '>':
		return true
	}
	return false
}

// RedactError returns err with any credential-bearing URLs in its message
// redacted while preserving errors.Is/errors.As unwrapping.
func RedactError(err error, rawURLs ...string) error {
	if err == nil {
		return nil
	}
	original := err.Error()
	msg := original
	for _, raw := range rawURLs {
		if raw == "" {
			continue
		}
		red := RedactURL(raw)
		if red == raw {
			continue
		}
		msg = strings.ReplaceAll(msg, raw, red)
	}
	msg = RedactText(msg)
	if msg == original {
		return err
	}
	return &redactedError{msg: msg, err: err}
}

type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }
