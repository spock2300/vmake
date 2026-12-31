package pathseg

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
)

const (
	CompactSlugMaxLen      = 12
	CompactSlugDigestBytes = 6
	CompactSlugDigestHex   = CompactSlugDigestBytes * 2
)

// CompactSlug maps a relative package or member path to a bounded, portable
// directory segment (<slug>-<12hex>, <= 25 chars) safe on Windows and Unix.
func CompactSlug(rel, emptyPrefix string) string {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "." {
		rel = ""
	}
	sum := sha256.Sum256([]byte(rel))
	var b strings.Builder
	for _, r := range rel {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	prefix := strings.TrimRight(b.String(), ".")
	if len(prefix) > CompactSlugMaxLen {
		prefix = strings.TrimRight(prefix[:CompactSlugMaxLen], ".")
	}
	if prefix == "" {
		prefix = emptyPrefix
	}
	return prefix + "-" + hex.EncodeToString(sum[:CompactSlugDigestBytes])
}

// Validate checks one portable path segment shared by package IDs, container
// IDs and source keys. The rules are platform-independent so a project accepted
// on one host remains safe on Windows and macOS.
func Validate(segment string) error {
	if segment == "" {
		return fmt.Errorf("empty path segment")
	}
	if segment == "." || segment == ".." {
		return fmt.Errorf("invalid path segment %q", segment)
	}
	if strings.ContainsAny(segment, `/\`) {
		return fmt.Errorf("invalid path segment %q: path separators are not allowed", segment)
	}
	for _, r := range segment {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid path segment %q: control characters are not allowed", segment)
		}
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-') {
			return fmt.Errorf("invalid path segment %q: character %q is not portable", segment, r)
		}
	}
	if strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") {
		return fmt.Errorf("invalid path segment %q: trailing dot or space", segment)
	}
	if reservedDeviceName(segment) {
		return fmt.Errorf("invalid path segment %q: reserved device name on Windows", segment)
	}
	return nil
}

func reservedDeviceName(segment string) bool {
	base := segment
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}
