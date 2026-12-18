package fs

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

func ValidateInstallDestination(rel string) error {
	clean := path.Clean(rel)
	if !filepath.IsLocal(filepath.FromSlash(clean)) || strings.ContainsAny(rel, `\:`) ||
		strings.IndexFunc(rel, unicode.IsControl) >= 0 || strings.Contains("/"+rel+"/", "/../") {
		return fmt.Errorf("install destination %q must be relative to the install prefix; use / separators, no .. components, volume names, backslashes or control characters", rel)
	}
	return nil
}

func ResolveInstallDestination(prefix string, parts ...string) (string, error) {
	if prefix == "" {
		return "", fmt.Errorf("install prefix is empty")
	}
	dest := prefix
	for _, part := range parts {
		if err := ValidateInstallDestination(part); err != nil {
			return "", err
		}
		dest = filepath.Join(dest, filepath.FromSlash(part))
	}
	if err := validateManagedPath(prefix, dest, "use a real path inside the install prefix"); err != nil {
		return "", fmt.Errorf("install destination: %w", err)
	}
	return dest, nil
}
