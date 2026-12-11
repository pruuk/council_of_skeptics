package estimator

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

var codeExtensions = map[string]struct{}{
	".go": {}, ".rs": {}, ".py": {}, ".js": {}, ".ts": {}, ".tsx": {}, ".jsx": {},
	".java": {}, ".c": {}, ".cpp": {}, ".cc": {}, ".cxx": {}, ".h": {}, ".hpp": {},
	".cs": {}, ".rb": {}, ".php": {}, ".swift": {}, ".kt": {}, ".kts": {},
	".sql": {}, ".sh": {}, ".bash": {}, ".zsh": {}, ".ps1": {},
	".tf": {}, ".tfvars": {}, ".proto": {}, ".graphql": {}, ".gql": {},
	".yaml": {}, ".yml": {}, ".json": {}, ".toml": {}, ".xml": {},
	".html": {}, ".htm": {}, ".css": {}, ".scss": {}, ".sass": {}, ".less": {},
	".lua": {}, ".zig": {}, ".ex": {}, ".exs": {}, ".erl": {}, ".hs": {},
	".ml": {}, ".scala": {}, ".r": {}, ".m": {}, ".mm": {}, ".dart": {},
	".vue": {}, ".svelte": {}, ".nix": {}, ".cmake": {}, ".mk": {},
	".gradle": {}, ".mod": {}, ".sum": {},
}

var codeBasenames = map[string]struct{}{
	"makefile":       {},
	"dockerfile":     {},
	"containerfile":  {},
	"justfile":       {},
	"go.mod":         {},
	"go.sum":         {},
	"cargo.toml":     {},
	"package.json":   {},
	"pyproject.toml": {},
	"cmakelists.txt": {},
	"gemfile":        {},
	"rakefile":       {},
	"jenkinsfile":    {},
	"vagrantfile":    {},
	"procfile":       {},
	".gitignore":     {},
	".dockerignore":  {},
}

var docExtensions = map[string]struct{}{
	".md":       {},
	".markdown": {},
	".txt":      {},
	".rst":      {},
	".adoc":     {},
	".org":      {},
}

var docBasenames = map[string]struct{}{
	"readme":       {},
	"design":       {},
	"spec":         {},
	"plan":         {},
	"prd":          {},
	"adr":          {},
	"changelog":    {},
	"license":      {},
	"notice":       {},
	"contributing": {},
}

// ValidKindOverrides returns a fresh copy of the supported explicit kind
// override values ("auto", "code", "spec", "copy").
func ValidKindOverrides() []string {
	return []string{"auto", "code", "spec", "copy"}
}

// ParseKindOverride strictly validates raw against the supported kind override
// values ("", or an exact member of ValidKindOverrides(): "auto", "code",
// "spec", "copy"), returning raw or secerr.ErrValidation on unknown or
// whitespace-padded values.
func ParseKindOverride(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	for _, v := range ValidKindOverrides() {
		if raw == v {
			return raw, nil
		}
	}
	return "", fmt.Errorf("%w: invalid kind %q (must be one of %q, %q, %q, or %q)",
		secerr.ErrValidation, raw, "auto", "code", "spec", "copy")
}

// recommendMode returns the recommended staging mode for an explicit non-auto
// target kind: ModeCAR when an explicit repoRoot or diffSpec is provided, and
// ModeBAR otherwise.
func recommendMode(repoRoot, diffSpec string) evidence.Mode {
	if repoRoot != "" || strings.TrimSpace(diffSpec) != "" {
		return evidence.ModeCAR
	}
	return evidence.ModeBAR
}

// ClassifyInputs performs Phase A pre-stage classification using only trusted
// CLI target paths and diffSpec (never touching untrusted repo config).
func ClassifyInputs(targets []string, diffSpec string) (InputClassification, error) {
	return ClassifyInputsWithRepo(targets, diffSpec, "")
}

// ClassifyInputsWithRepo performs Phase A pre-stage classification using only
// trusted target paths, diffSpec, and raw undefaulted repoRoot. When all
// targets are spec/doc files with no diff, providing an explicit non-empty
// repoRoot recommends ModeCAR (Plan CAR) while omitting repoRoot keeps ModeBAR.
func ClassifyInputsWithRepo(targets []string, diffSpec, repoRoot string) (InputClassification, error) {
	return ClassifyInputsWithKind(targets, diffSpec, repoRoot, "")
}

// ClassifyInputsWithKind performs Phase A pre-stage classification with an
// optional explicit kindOverride ("", "auto", "code", "spec", or "copy").
// When kindOverride is "" or "auto", exact legacy ClassifyInputsWithRepo
// behavior is preserved. Explicit "spec" and "copy" reject non-empty diffSpec
// with secerr.ErrValidation.
func ClassifyInputsWithKind(targets []string, diffSpec, repoRoot, kindOverride string) (InputClassification, error) {
	kind, err := ParseKindOverride(kindOverride)
	if err != nil {
		return InputClassification{}, err
	}
	if repoRoot != "" && strings.TrimSpace(repoRoot) == "" {
		return InputClassification{}, fmt.Errorf("%w: repo must not be whitespace-only", secerr.ErrValidation)
	}
	trimmedDiff := strings.TrimSpace(diffSpec)
	for i, raw := range targets {
		if strings.TrimSpace(raw) == "" {
			return InputClassification{}, fmt.Errorf("%w: target[%d] must not be empty or whitespace", secerr.ErrValidation, i)
		}
	}
	if len(targets) == 0 && trimmedDiff == "" {
		return InputClassification{}, fmt.Errorf("%w: at least one target or diff must be provided", secerr.ErrValidation)
	}

	if kind == "" || kind == "auto" {
		if trimmedDiff != "" {
			return InputClassification{
				TargetKind:      charter.TargetCode,
				RecommendedMode: evidence.ModeCAR,
			}, nil
		}

		for _, raw := range targets {
			if isCodeTarget(raw) {
				return InputClassification{
					TargetKind:      charter.TargetCode,
					RecommendedMode: evidence.ModeCAR,
				}, nil
			}
		}

		if repoRoot != "" {
			return InputClassification{
				TargetKind:      charter.TargetSpec,
				RecommendedMode: evidence.ModeCAR,
			}, nil
		}

		return InputClassification{
			TargetKind:      charter.TargetSpec,
			RecommendedMode: evidence.ModeBAR,
		}, nil
	}

	var targetKind charter.TargetKind
	switch kind {
	case "code":
		targetKind = charter.TargetCode
	case "spec":
		if trimmedDiff != "" {
			return InputClassification{}, fmt.Errorf("%w: kind %q cannot be combined with a diff", secerr.ErrValidation, kind)
		}
		targetKind = charter.TargetSpec
	case "copy":
		if trimmedDiff != "" {
			return InputClassification{}, fmt.Errorf("%w: kind %q cannot be combined with a diff", secerr.ErrValidation, kind)
		}
		targetKind = charter.TargetCopy
	}

	return InputClassification{
		TargetKind:      targetKind,
		RecommendedMode: recommendMode(repoRoot, trimmedDiff),
	}, nil
}

func isCodeTarget(rawPath string) bool {
	if info, err := os.Stat(rawPath); err == nil && info.IsDir() {
		return true
	}

	effectivePath := rawPath
	if resolved, err := filepath.EvalSymlinks(rawPath); err == nil {
		effectivePath = resolved
		if info, err := os.Stat(effectivePath); err == nil && info.IsDir() {
			return true
		}
	}

	base := filepath.Base(effectivePath)
	lowerBase := strings.ToLower(base)
	if _, ok := codeBasenames[lowerBase]; ok {
		return true
	}

	ext := strings.ToLower(filepath.Ext(base))
	if _, ok := codeExtensions[ext]; ok {
		return true
	}

	// Known doc extensions, doc basenames, and unknown extensionless files
	// fail safe to spec/BAR.
	if _, ok := docExtensions[ext]; ok {
		return false
	}
	if _, ok := docBasenames[lowerBase]; ok {
		return false
	}
	return false
}
