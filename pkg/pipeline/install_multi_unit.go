package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/build"
)

func installMultiUnitIntoPrefix(ctx *RuntimeContext, result *BuildResult, opts InstallOptions, effectivePrefix string, outputs build.InstallOutputs) error {
	stageBase, err := os.MkdirTemp(filepath.Dir(effectivePrefix), ".vmake-unit-install-*")
	if err != nil {
		return fmt.Errorf("create multi-unit install staging dir: %w", err)
	}
	defer os.RemoveAll(stageBase)

	type claimedFile struct {
		unit      string
		units     []string
		fileIdx   int
		pkg       string
		target    string
		src       string
		stagedSrc string
		sha       string
	}
	claims := make(map[string]claimedFile)
	var allFiles []build.InstalledFile
	unitOpts := unitInstallOptions{InstallOptions: opts, unifiedPrefix: effectivePrefix}

	for _, u := range result.Units {
		if !u.Install {
			continue
		}
		uStage, err := fs.ResolveInstallDestination(stageBase, u.Name)
		if err != nil {
			return fmt.Errorf("unit %q: %w", u.Name, err)
		}
		if err := os.MkdirAll(uStage, 0755); err != nil {
			return err
		}
		unitFiles, err := runUnitInstaller(ctx, u, uStage, unitOpts, outputs)
		if err != nil {
			return fmt.Errorf("unit %q: %w", u.Name, err)
		}

		if err := checkInstallMetadata(uStage, unitFiles); err != nil {
			return fmt.Errorf("unit %q: %w", u.Name, err)
		}
		for _, f := range unitFiles {
			rel, relErr := filepath.Rel(uStage, f.Destination)
			if relErr != nil {
				return fmt.Errorf("unit %q: compute relative install path for %s: %w", u.Name, f.Destination, relErr)
			}
			relSlash := filepath.ToSlash(rel)
			finalDest, err := fs.ResolveInstallDestination(effectivePrefix, relSlash)
			if err != nil {
				return fmt.Errorf("unit %q: %w", u.Name, err)
			}

			if prev, exists := claims[relSlash]; exists {
				same, prevHash, curHash, err := filesIdentical(prev.src, prev.stagedSrc, prev.sha, f.Source, f.Destination)
				if err != nil {
					return err
				}
				prev.sha = prevHash
				if !same {
					return fmt.Errorf("install conflict at %q: unit %q (%s:%s, %s, sha256=%s) conflicts with unit %q (%s:%s, %s, sha256=%s)",
						relSlash, prev.unit, prev.pkg, prev.target, prev.src, prevHash[:12], u.Name, f.Package, f.Target, f.Source, curHash[:12])
				}
				if !slices.Contains(prev.units, u.Name) {
					prev.units = append(prev.units, u.Name)
					allFiles[prev.fileIdx].Units = append([]string(nil), prev.units...)
				}
				claims[relSlash] = prev
				continue
			}

			claims[relSlash] = claimedFile{
				unit:      u.Name,
				units:     []string{u.Name},
				fileIdx:   len(allFiles),
				pkg:       f.Package,
				target:    f.Target,
				src:       f.Source,
				stagedSrc: f.Destination,
			}
			if err := fs.CheckInstallMarkerDestination(effectivePrefix, finalDest); err != nil {
				return fmt.Errorf("unit %q: %w", u.Name, err)
			}
			if err := os.MkdirAll(filepath.Dir(finalDest), 0755); err != nil {
				return err
			}
			if err := build.CopyFile(f.Destination, finalDest); err != nil {
				return err
			}
			f.Unit = u.Name
			f.Units = []string{u.Name}
			f.Destination = finalDest
			allFiles = append(allFiles, f)
		}
	}

	for i := range allFiles {
		slices.Sort(allFiles[i].Units)
	}
	result.InstallFiles = allFiles
	return nil
}

func filesIdentical(prevSrc, prevStaged, prevHash, curSrc, curStaged string) (bool, string, string, error) {
	if prevSrc != "" && curSrc != "" {
		a, err1 := filepath.Abs(prevSrc)
		b, err2 := filepath.Abs(curSrc)
		if err1 == nil && err2 == nil && a == b {
			return true, prevHash, prevHash, nil
		}
	}
	var err error
	if prevHash == "" {
		prevHash, err = fileSHA256(prevStaged)
		if err != nil {
			return false, "", "", err
		}
	}
	curHash, err := fileSHA256(curStaged)
	if err != nil {
		return false, prevHash, "", err
	}
	return prevHash == curHash, prevHash, curHash, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
