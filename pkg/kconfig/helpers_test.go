package kconfig

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// firstDiff reports the first differing line with a little context.
func firstDiff(got, want string) string {
	if got == want {
		return ""
	}
	g := strings.Split(got, "\n")
	w := strings.Split(want, "\n")
	for i := 0; i < len(g) && i < len(w); i++ {
		if g[i] != w[i] {
			start := i - 2
			if start < 0 {
				start = 0
			}
			var b strings.Builder
			b.WriteString("line ")
			b.WriteString(strconv.Itoa(i + 1))
			b.WriteString(":\n")
			for j := start; j <= i+2 && j < len(w); j++ {
				b.WriteString("  want: " + w[j] + "\n")
				if j < len(g) {
					b.WriteString("  got:  " + g[j] + "\n")
				}
			}
			return b.String()
		}
	}
	if len(g) != len(w) {
		return "line count " + strconv.Itoa(len(g)) + " != " + strconv.Itoa(len(w)) + " (got/want)"
	}
	return "contents differ"
}
