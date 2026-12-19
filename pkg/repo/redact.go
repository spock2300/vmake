package repo

import (
	"strings"

	"github.com/spock2300/vmake/internal/urlredact"
)

// RedactURL removes credentials from a URL-like string while preserving local
// paths that contain '@' and credential-free URLs verbatim.
func RedactURL(raw string) string {
	return urlredact.RedactURL(raw)
}

func redactURLs(urls []string) []string {
	out := make([]string, len(urls))
	for i, raw := range urls {
		out[i] = RedactURL(raw)
	}
	return out
}

func redactURLList(urls []string) string {
	return strings.Join(redactURLs(urls), ", ")
}

func redactError(err error, rawURLs ...string) error {
	return urlredact.RedactError(err, rawURLs...)
}
