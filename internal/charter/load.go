package charter

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

//go:embed builtin/*.yaml
var builtinFS embed.FS

// builtinOrder defines the canonical deterministic roster order for all 19
// embedded built-in charters (5 Code/Spec Core + 7 Code/Spec Specialist +
// 4 Copy Core + 3 Copy Specialist).
var builtinOrder = []string{
	"intent-requirements",
	"ruleset-compliance",
	"architecture-anti-sprawl",
	"hostile-generalist",
	"test-integrity",
	"security-abuse",
	"state-data-integrity",
	"concurrency-distributed",
	"api-integration-contracts",
	"rules-interactions-emergent",
	"performance-resilience",
	"product-ux-design",
	"copy-ai-tells",
	"copy-continuity-canon",
	"copy-narrative-coherence",
	"copy-prose-craft",
	"copy-commercial-viability",
	"copy-interactive-game",
	"copy-hostile-reader",
}

// ParseYAML strictly decodes a single-document YAML charter with KnownFields(true)
// and validates all charter invariants.
func ParseYAML(data []byte) (Charter, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var c Charter
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return Charter{}, fmt.Errorf("%w: charter YAML is empty", secerr.ErrValidation)
		}
		return Charter{}, fmt.Errorf("%w: decode charter YAML: %v", secerr.ErrValidation, err)
	}

	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Charter{}, fmt.Errorf("%w: multi-document charter YAML is not permitted", secerr.ErrValidation)
	}

	if err := c.Validate(); err != nil {
		return Charter{}, err
	}
	return c, nil
}

// LoadBuiltins loads and validates all embedded built-in charters in deterministic roster order.
func LoadBuiltins() ([]Charter, error) {
	entries, err := fs.ReadDir(builtinFS, "builtin")
	if err != nil {
		return nil, fmt.Errorf("read embedded builtin charters: %w", err)
	}

	byID := make(map[string]Charter, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		data, err := builtinFS.ReadFile(path.Join("builtin", entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read embedded charter %q: %w", entry.Name(), err)
		}
		c, err := ParseYAML(data)
		if err != nil {
			return nil, fmt.Errorf("embedded charter %q: %w", entry.Name(), err)
		}
		if _, dup := byID[c.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate embedded charter id %q", secerr.ErrValidation, c.ID)
		}
		c.Source = SourceBuiltin
		byID[c.ID] = c
	}

	result := make([]Charter, 0, len(byID))
	placed := make(map[string]struct{}, len(byID))
	for _, id := range builtinOrder {
		c, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("%w: missing required builtin charter %q", secerr.ErrValidation, id)
		}
		result = append(result, c)
		placed[id] = struct{}{}
	}

	if len(placed) < len(byID) {
		extras := make([]string, 0, len(byID)-len(placed))
		for id := range byID {
			if _, ok := placed[id]; !ok {
				extras = append(extras, id)
			}
		}
		sort.Strings(extras)
		for _, id := range extras {
			result = append(result, byID[id])
		}
	}

	return result, nil
}

// SelectForTarget filters catalog for the given review mode ("bar" or "car"),
// classified targetKind (TargetSpec, TargetCode, or TargetCopy), and optional requested charter IDs.
// When requested is empty, all compatible charters are returned in catalog order.
// When requested is non-empty, unknown/empty IDs and incompatible charters return
// secerr.ErrValidation, and the result is deduplicated while preserving catalog order.
func SelectForTarget(catalog []Charter, mode string, targetKind TargetKind, requested []string) ([]Charter, error) {
	switch mode {
	case "bar", "car":
	default:
		return nil, fmt.Errorf("%w: invalid review mode %q (must be \"bar\" or \"car\")", secerr.ErrValidation, mode)
	}
	switch targetKind {
	case TargetSpec, TargetCode, TargetCopy:
	default:
		return nil, fmt.Errorf("%w: invalid review target kind %q (must be %q, %q, or %q)", secerr.ErrValidation, targetKind, TargetSpec, TargetCode, TargetCopy)
	}

	if len(requested) == 0 {
		selected := make([]Charter, 0, len(catalog))
		for _, c := range catalog {
			if c.CompatibleWith(mode, targetKind) {
				selected = append(selected, c)
			}
		}
		return selected, nil
	}

	byID := make(map[string]Charter, len(catalog))
	for _, c := range catalog {
		byID[c.ID] = c
	}

	wanted := make(map[string]struct{}, len(requested))
	for _, id := range requested {
		if strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("%w: charter ID must not be empty", secerr.ErrValidation)
		}
		c, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("%w: unknown charter ID %q", secerr.ErrValidation, id)
		}
		if !c.CompatibleWith(mode, targetKind) {
			return nil, fmt.Errorf("%w: charter %q (targets %q) is not compatible with mode %q and target kind %q", secerr.ErrValidation, c.ID, c.Targets, mode, targetKind)
		}
		wanted[id] = struct{}{}
	}

	selected := make([]Charter, 0, len(wanted))
	for _, c := range catalog {
		if _, ok := wanted[c.ID]; ok {
			selected = append(selected, c)
		}
	}
	return selected, nil
}

// Select filters catalog for the given review mode ("bar" or "car") and optional requested charter IDs.
// When requested is empty, only compatible GroupCore charters are returned (5 built-in Core charters
// in both BAR and CAR). When requested is non-empty, Select delegates directly to SelectForTarget
// across all charters in catalog.
func Select(catalog []Charter, mode string, requested []string) ([]Charter, error) {
	var defaultTarget TargetKind
	switch mode {
	case "bar":
		defaultTarget = TargetSpec
	case "car":
		defaultTarget = TargetCode
	default:
		return nil, fmt.Errorf("%w: invalid review mode %q (must be \"bar\" or \"car\")", secerr.ErrValidation, mode)
	}

	if len(requested) == 0 {
		selected := make([]Charter, 0, len(catalog))
		for _, c := range catalog {
			if c.Group == GroupCore && c.CompatibleWith(mode, defaultTarget) {
				selected = append(selected, c)
			}
		}
		return selected, nil
	}

	return SelectForTarget(catalog, mode, defaultTarget, requested)
}
