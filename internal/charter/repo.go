package charter

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/safeyaml"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

const (
	repoSkepticsDir          = ".skeptics"
	repoChartersRelDir       = ".skeptics/charters"
	maxRepoCharterDirEntries = 32
	maxRepoCharterFiles      = 20
	reservedAdjudicatorID    = "adjudicator"
)

// LoadRepoCharters discovers and validates additive-only repo-local custom charters
// under <repoRoot>/.skeptics/charters/*.yaml. Missing .skeptics or .skeptics/charters
// directories return (nil, nil). All trust-boundary, structural, and collision errors
// fail closed with secerr.ErrTrustBoundary.
func LoadRepoCharters(repoRoot string, builtins []Charter) ([]Charter, error) {
	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: open repo root %q: %v", secerr.ErrTrustBoundary, repoRoot, err)
	}
	defer root.Close()

	if err := safeyaml.VerifyConfinedDir(root, repoRoot, repoSkepticsDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if err := safeyaml.VerifyConfinedDir(root, repoRoot, repoChartersRelDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	dirFile, err := root.Open(filepath.FromSlash(repoChartersRelDir))
	if err != nil {
		return nil, fmt.Errorf("%w: open %s: %v", secerr.ErrTrustBoundary, filepath.Join(repoRoot, filepath.FromSlash(repoChartersRelDir)), err)
	}
	defer dirFile.Close()

	entries, err := dirFile.ReadDir(maxRepoCharterDirEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: read %s: %v", secerr.ErrTrustBoundary, filepath.Join(repoRoot, filepath.FromSlash(repoChartersRelDir)), err)
	}
	if len(entries) > maxRepoCharterDirEntries {
		return nil, fmt.Errorf("%w: %s exceeds maximum of %d directory entries", secerr.ErrTrustBoundary, filepath.Join(repoRoot, filepath.FromSlash(repoChartersRelDir)), maxRepoCharterDirEntries)
	}

	builtinIDs := make(map[string]struct{}, len(builtins))
	for _, b := range builtins {
		builtinIDs[b.ID] = struct{}{}
	}
	repoIDs := make(map[string]struct{}, len(entries))

	var loaded []Charter
	yamlCount := 0

	for _, entry := range entries {
		name := entry.Name()
		relPath := filepath.Join(filepath.FromSlash(repoChartersRelDir), name)
		fullPath := filepath.Join(repoRoot, relPath)

		linfo, err := root.Lstat(relPath)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", secerr.ErrTrustBoundary, fullPath, err)
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %s: symlink entry is not permitted", secerr.ErrTrustBoundary, fullPath)
		}
		if linfo.Mode()&os.ModeIrregular != 0 {
			return nil, fmt.Errorf("%w: %s: irregular entry is not permitted", secerr.ErrTrustBoundary, fullPath)
		}
		if linfo.IsDir() {
			return nil, fmt.Errorf("%w: %s: subdirectories inside .skeptics/charters are not permitted", secerr.ErrTrustBoundary, fullPath)
		}
		if !linfo.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: %s: non-regular file is not permitted", secerr.ErrTrustBoundary, fullPath)
		}

		if !strings.HasSuffix(name, ".yaml") {
			continue
		}

		yamlCount++
		if yamlCount > maxRepoCharterFiles {
			return nil, fmt.Errorf("%w: %s exceeds maximum of %d charter YAML files", secerr.ErrTrustBoundary, filepath.Join(repoRoot, filepath.FromSlash(repoChartersRelDir)), maxRepoCharterFiles)
		}

		data, err := safeyaml.ReadConfinedRegularFile(root, repoRoot, relPath, safeyaml.DefaultMaxUntrustedBytes)
		if err != nil {
			return nil, err
		}

		var c Charter
		if err := safeyaml.DecodeSingleDocNoAliases(data, &c, secerr.ErrTrustBoundary); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", secerr.ErrTrustBoundary, fullPath, err)
		}
		if err := c.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", secerr.ErrTrustBoundary, fullPath, err)
		}
		if c.Group != GroupSpecialist {
			return nil, fmt.Errorf("%w: %s: repo charter %q must have group %q, got %q", secerr.ErrTrustBoundary, fullPath, c.ID, GroupSpecialist, c.Group)
		}
		if c.ID == reservedAdjudicatorID {
			return nil, fmt.Errorf("%w: %s: charter id %q is reserved", secerr.ErrTrustBoundary, fullPath, c.ID)
		}
		if _, collision := builtinIDs[c.ID]; collision {
			return nil, fmt.Errorf("%w: %s: repo charter id %q collides with built-in charter", secerr.ErrTrustBoundary, fullPath, c.ID)
		}
		if _, dup := repoIDs[c.ID]; dup {
			return nil, fmt.Errorf("%w: %s: duplicate repo charter id %q", secerr.ErrTrustBoundary, fullPath, c.ID)
		}

		repoIDs[c.ID] = struct{}{}
		c.Source = SourceRepo
		loaded = append(loaded, c)
	}

	sort.Slice(loaded, func(i, j int) bool {
		return loaded[i].ID < loaded[j].ID
	})
	return loaded, nil
}
