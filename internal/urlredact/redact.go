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
		return raw[:i+3] + redactAuthority(raw[i+3:])
	}
	if strings.HasPrefix(raw, "//") {
		return "//" + redactAuthority(raw[2:])
	}
	if looksLikeLocalPath(raw) {
		return raw
	}
	if prefix, rest, ok := splitInvalidSchemeDoubleSlash(raw); ok {
		return prefix + redactAuthority(rest)
	}
	if prefix, rest, ok := splitKnownSchemeColon(raw); ok {
		return prefix + redactSchemeLess(rest)
	}
	return redactSchemeLess(raw)
}

func redactAuthority(rest string) string {
	cut := len(rest)
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		cut = j
	}
	authority, tail := rest[:cut], rest[cut:]
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	return authority + tail
}

func redactSchemeLess(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		return "//" + redactAuthority(raw[2:])
	}
	if looksLikeLocalPath(raw) {
		return raw
	}
	if prefix, rest, ok := splitInvalidSchemeDoubleSlash(raw); ok {
		return prefix + redactAuthority(rest)
	}
	at := strings.IndexByte(raw, '@')
	if at < 0 {
		return raw
	}
	if at == 0 {
		rest := raw[1:]
		if strings.ContainsAny(rest, ":/.") || strings.HasPrefix(rest, "[") {
			return rest
		}
		return raw
	}
	before := raw[:at]
	if strings.ContainsAny(before, `/\`) {
		return raw
	}
	after := raw[at+1:]
	if !strings.Contains(before, ":") && !strings.Contains(after, ":") {
		return raw
	}
	boundary := len(raw)
	for i := at; i < len(raw); i++ {
		if raw[i] == '/' || raw[i] == '\\' || raw[i] == ':' {
			boundary = i
			break
		}
	}
	cut := strings.LastIndexByte(raw[:boundary], '@')
	if cut < 0 {
		return raw
	}
	return raw[cut+1:]
}

func splitInvalidSchemeDoubleSlash(raw string) (prefix, rest string, ok bool) {
	if strings.HasPrefix(raw, "//") {
		return "", "", false
	}
	j := strings.Index(raw, "//")
	if j <= 1 {
		return "", "", false
	}
	scheme := raw[:j]
	if !isSchemeName(scheme) {
		return "", "", false
	}
	rest = raw[j+2:]
	if !isKnownScheme(scheme) && !authorityHasCredentials(rest) {
		return "", "", false
	}
	return raw[:j+2], rest, true
}

func authorityHasCredentials(rest string) bool {
	cut := len(rest)
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		cut = j
	}
	authority := rest[:cut]
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		return false
	}
	if at == 0 {
		return true
	}
	if strings.Contains(authority[:at], ":") {
		return true
	}
	return strings.ContainsAny(authority[at+1:], ".:")
}

func splitKnownSchemeColon(raw string) (prefix, rest string, ok bool) {
	i := strings.IndexByte(raw, ':')
	if i <= 0 || !isKnownScheme(raw[:i]) {
		return "", "", false
	}
	return raw[:i+1], raw[i+1:], true
}

func isSchemeName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
				return false
			}
			continue
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '+' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func isKnownScheme(s string) bool {
	switch strings.ToLower(s) {
	case "http", "https", "ssh", "git", "file", "ftp", "ftps", "sftp", "git+ssh", "ssh+git":
		return true
	}
	return false
}

func looksLikeLocalPath(s string) bool {
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") ||
		strings.HasPrefix(s, `.\`) || strings.HasPrefix(s, `..\`) || strings.HasPrefix(s, `\\`) {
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
	msg := RedactText(original)
	for _, raw := range rawURLs {
		if raw == "" {
			continue
		}
		red := RedactURL(raw)
		if red != raw {
			msg = strings.ReplaceAll(msg, raw, red)
		}
		if user := credentialUsername(raw); user != "" {
			msg = strings.ReplaceAll(msg, user+":", "<redacted>:")
			msg = strings.ReplaceAll(msg, user+"@", "<redacted>@")
		}
	}
	if msg == original {
		return err
	}
	return &redactedError{msg: msg, err: err}
}

func credentialUsername(raw string) string {
	rest := raw
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	} else if strings.HasPrefix(rest, "//") {
		rest = rest[2:]
	} else if j := strings.Index(rest, "//"); j > 0 && isSchemeName(rest[:j]) {
		rest = rest[j+2:]
	}
	cut := len(rest)
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		cut = j
	}
	at := strings.IndexByte(rest[:cut], '@')
	if at <= 0 {
		return ""
	}
	userinfo := rest[:at]
	i := strings.IndexByte(userinfo, ':')
	if i <= 0 {
		return ""
	}
	return userinfo[:i]
}

type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }
