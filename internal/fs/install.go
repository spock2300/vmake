package fs

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

const InstallOwnershipMarker = ".vmake-install"

func InstallMarkerInfo(prefix string) (os.FileInfo, error) {
	path := filepath.Join(prefix, InstallOwnershipMarker)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect install ownership marker %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("reserved install ownership marker %q must be a regular file; use a new or empty directory", path)
	}
	return info, nil
}

func CheckInstallMarkerDestination(prefix, dest string) error {
	marker, err := InstallMarkerInfo(prefix)
	if err != nil || marker == nil {
		return err
	}
	info, err := os.Lstat(dest)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("inspect install destination %q: %w", dest, err)
	}
	if filepath.Clean(dest) == filepath.Join(prefix, InstallOwnershipMarker) || (info != nil && os.SameFile(marker, info)) {
		return fmt.Errorf("install destination %q is reserved for the ownership marker %s; use a subdirectory", dest, InstallOwnershipMarker)
	}
	return nil
}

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
