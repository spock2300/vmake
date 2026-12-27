package pkgvis

import (
	"fmt"
	"path/filepath"
	"strings"
)

const localRootPrefix = "@local"

func VisibilityPath(isLocal bool, pkgID string) string {
	slashedID := filepath.ToSlash(pkgID)
	if isLocal {
		rel := strings.Trim(strings.TrimPrefix(slashedID, "//"), "/")
		if rel == "" {
			return localRootPrefix
		}
		return localRootPrefix + "/" + rel
	}
	return strings.Trim(slashedID, "/")
}

type InternalUseError struct {
	From string
	To   string
}

func (e *InternalUseError) Error() string {
	return fmt.Sprintf("use of internal package %q not allowed from package %q", e.To, e.From)
}

func CheckInternal(fromID, fromVisPath, toID, toVisPath string) error {
	if fromID == toID || toVisPath == "" || fromVisPath == "" {
		return nil
	}
	normTo := strings.Trim(toVisPath, "/")
	parts := strings.Split(normTo, "/")
	minInternalIdx := 2
	if parts[0] == localRootPrefix {
		minInternalIdx = 1
	}
	lastInternal := -1
	for i := minInternalIdx; i < len(parts); i++ {
		if parts[i] == "internal" {
			lastInternal = i
		}
	}
	if lastInternal < 0 {
		return nil
	}
	parentPrefix := strings.Join(parts[:lastInternal], "/")
	normFrom := strings.Trim(fromVisPath, "/")
	if parentPrefix == "" {
		return nil
	}
	if normFrom == parentPrefix || strings.HasPrefix(normFrom, parentPrefix+"/") {
		return nil
	}
	return &InternalUseError{From: fromID, To: toID}
}
