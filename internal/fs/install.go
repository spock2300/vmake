package fs

import (
	"errors"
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

func EnsureInstallMarker(prefix string) error {
	if err := EnsureDir(prefix); err != nil {
		return err
	}
	if info, err := InstallMarkerInfo(prefix); err != nil || info != nil {
		return err
	}
	marker, err := ResolveInstallDestination(prefix, InstallOwnershipMarker)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("create install prefix marker: %w", err)
	}
	_, err = file.WriteString("vmake\n")
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write install prefix marker: %w", errors.Join(err, os.Remove(marker)))
	}
	return nil
}

func CheckInstallMarkerDestination(prefix, dest string) error {
	marker, err := InstallMarkerInfo(prefix)
	if err != nil {
		return err
	}
	conflict := WithinDir(filepath.Join(prefix, InstallOwnershipMarker), dest)
	if !conflict && marker != nil {
		info, err := os.Lstat(dest)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("inspect install destination %q: %w", dest, err)
		}
		conflict = info != nil && os.SameFile(marker, info)
	}
	if conflict {
		return fmt.Errorf("install destination %q is reserved for the ownership marker %s; use a subdirectory", dest, InstallOwnershipMarker)
	}
	return nil
}

func CanonicalInstallPath(path string) string {
	path = filepath.Clean(path)
	for parent := path; ; parent = filepath.Dir(parent) {
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			suffix, err := filepath.Rel(parent, path)
			if err == nil {
				return filepath.Join(resolved, suffix)
			}
		}
		if parent == filepath.Dir(parent) {
			return path
		}
	}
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
