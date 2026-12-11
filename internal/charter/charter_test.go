package charter_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/charter"
	"github.com/pruuk/council_of_skeptics/internal/safeyaml"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestLoadBuiltins(t *testing.T) {
	got, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins() unexpected error: %v", err)
	}

	wantOrder := []string{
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

	if len(got) != len(wantOrder) {
		t.Fatalf("LoadBuiltins() returned %d charters, want %d", len(got), len(wantOrder))
	}

	wantCore := map[string]bool{
		"intent-requirements":      true,
		"ruleset-compliance":       true,
		"architecture-anti-sprawl": true,
		"hostile-generalist":       true,
		"test-integrity":           true,
		"copy-ai-tells":            true,
		"copy-continuity-canon":    true,
		"copy-narrative-coherence": true,
		"copy-prose-craft":         true,
	}

	wantCopy := map[string]bool{
		"copy-ai-tells":             true,
		"copy-continuity-canon":     true,
		"copy-narrative-coherence":  true,
		"copy-prose-craft":          true,
		"copy-commercial-viability": true,
		"copy-interactive-game":     true,
		"copy-hostile-reader":       true,
	}

	seen := make(map[string]struct{}, len(got))
	gotOrder := make([]string, 0, len(got))
	byID := make(map[string]charter.Charter, len(got))
	codeCoreCount := 0
	codeSpecialistCount := 0
	copyCoreCount := 0
	copySpecialistCount := 0
	for _, c := range got {
		if _, dup := seen[c.ID]; dup {
			t.Fatalf("LoadBuiltins() returned duplicate charter ID %q", c.ID)
		}
		seen[c.ID] = struct{}{}
		gotOrder = append(gotOrder, c.ID)
		byID[c.ID] = c

		if err := c.Validate(); err != nil {
			t.Errorf("builtin charter %q failed Validate(): %v", c.ID, err)
		}
		if c.Source != charter.SourceBuiltin {
			t.Errorf("builtin charter %q Source = %q, want %q", c.ID, c.Source, charter.SourceBuiltin)
		}
		if wantCore[c.ID] {
			if wantCopy[c.ID] {
				copyCoreCount++
			} else {
				codeCoreCount++
			}
			if c.Group != charter.GroupCore {
				t.Errorf("builtin charter %q has group %q, want %q", c.ID, c.Group, charter.GroupCore)
			}
		} else {
			if wantCopy[c.ID] {
				copySpecialistCount++
			} else {
				codeSpecialistCount++
			}
			if c.Group != charter.GroupSpecialist {
				t.Errorf("builtin charter %q has group %q, want %q", c.ID, c.Group, charter.GroupSpecialist)
			}
			if len(c.ActivationSignals) == 0 {
				t.Errorf("specialist builtin charter %q must declare non-empty activation_signals", c.ID)
			}
		}
	}

	if codeCoreCount != 5 || codeSpecialistCount != 7 || copyCoreCount != 4 || copySpecialistCount != 3 {
		t.Fatalf("LoadBuiltins() counts: codeCore=%d codeSpecialist=%d copyCore=%d copySpecialist=%d, want 5/7/4/3",
			codeCoreCount, codeSpecialistCount, copyCoreCount, copySpecialistCount)
	}

	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("LoadBuiltins() roster order = %v, want %v", gotOrder, wantOrder)
	}

	if strings.TrimSpace(byID["hostile-generalist"].Stage3Guidance) == "" {
		t.Errorf("hostile-generalist must carry non-empty Stage3Guidance")
	}

	if byID["test-integrity"].Targets != charter.TargetBoth {
		t.Errorf("test-integrity Targets = %q, want %q", byID["test-integrity"].Targets, charter.TargetBoth)
	}
	if !byID["test-integrity"].CompatibleWith("bar", charter.TargetSpec) {
		t.Errorf("test-integrity CompatibleWith(bar, spec) = false, want true")
	}

	for _, id := range wantOrder {
		wantTarget := charter.TargetBoth
		if wantCopy[id] {
			wantTarget = charter.TargetCopy
		}
		if byID[id].Targets != wantTarget {
			t.Errorf("builtin charter %q Targets = %q, want %q", id, byID[id].Targets, wantTarget)
		}
	}

	hasChecklistMatch := func(c charter.Charter, keywords ...string) bool {
		for _, item := range c.Checklist {
			low := strings.ToLower(item)
			for _, kw := range keywords {
				if strings.Contains(low, kw) {
					return true
				}
			}
		}
		return false
	}
	if !hasChecklistMatch(byID["architecture-anti-sprawl"], "split", "monolithic", "oversized") {
		t.Errorf("architecture-anti-sprawl checklist must include plan-size/splitting guidance; got %v", byID["architecture-anti-sprawl"].Checklist)
	}
	if !hasChecklistMatch(byID["intent-requirements"], "right-sized", "split", "deliverables", "slice") {
		t.Errorf("intent-requirements checklist must include scope right-sizing/splitting guidance; got %v", byID["intent-requirements"].Checklist)
	}
}

func TestCompatibleWithTruthTable(t *testing.T) {
	cases := []struct {
		mode           string
		reviewTarget   charter.TargetKind
		charterTargets charter.TargetKind
		want           bool
	}{
		// (bar, spec) -> TargetBoth || TargetSpec
		{"bar", charter.TargetSpec, charter.TargetBoth, true},
		{"bar", charter.TargetSpec, charter.TargetSpec, true},
		{"bar", charter.TargetSpec, charter.TargetCode, false},
		{"bar", charter.TargetSpec, charter.TargetCopy, false},
		// (bar, code) -> TargetBoth
		{"bar", charter.TargetCode, charter.TargetBoth, true},
		{"bar", charter.TargetCode, charter.TargetSpec, false},
		{"bar", charter.TargetCode, charter.TargetCode, false},
		{"bar", charter.TargetCode, charter.TargetCopy, false},
		// (bar, copy) -> TargetCopy only
		{"bar", charter.TargetCopy, charter.TargetCopy, true},
		{"bar", charter.TargetCopy, charter.TargetBoth, false},
		{"bar", charter.TargetCopy, charter.TargetSpec, false},
		{"bar", charter.TargetCopy, charter.TargetCode, false},
		// (car, spec) -> TargetBoth || TargetSpec
		{"car", charter.TargetSpec, charter.TargetBoth, true},
		{"car", charter.TargetSpec, charter.TargetSpec, true},
		{"car", charter.TargetSpec, charter.TargetCode, false},
		{"car", charter.TargetSpec, charter.TargetCopy, false},
		// (car, code) -> TargetBoth || TargetCode
		{"car", charter.TargetCode, charter.TargetBoth, true},
		{"car", charter.TargetCode, charter.TargetSpec, false},
		{"car", charter.TargetCode, charter.TargetCode, true},
		{"car", charter.TargetCode, charter.TargetCopy, false},
		// (car, copy) -> TargetCopy only
		{"car", charter.TargetCopy, charter.TargetCopy, true},
		{"car", charter.TargetCopy, charter.TargetBoth, false},
		{"car", charter.TargetCopy, charter.TargetSpec, false},
		{"car", charter.TargetCopy, charter.TargetCode, false},
		// Invalid combinations fail closed
		{"", charter.TargetSpec, charter.TargetBoth, false},
		{"", charter.TargetCopy, charter.TargetCopy, false},
		{"auto", charter.TargetSpec, charter.TargetBoth, false},
		{"auto", charter.TargetCopy, charter.TargetCopy, false},
		{"bar", charter.TargetBoth, charter.TargetBoth, false},
		{"car", charter.TargetBoth, charter.TargetBoth, false},
		{"bar", charter.TargetKind(""), charter.TargetBoth, false},
		{"bar", charter.TargetKind("invalid"), charter.TargetBoth, false},
		{"car", charter.TargetCode, charter.TargetKind("invalid"), false},
	}

	for _, tc := range cases {
		c := charter.Charter{ID: "sample", Targets: tc.charterTargets}
		got := c.CompatibleWith(tc.mode, tc.reviewTarget)
		if got != tc.want {
			t.Errorf("Charter{Targets:%q}.CompatibleWith(%q, %q) = %v, want %v",
				tc.charterTargets, tc.mode, tc.reviewTarget, got, tc.want)
		}
	}
}

func TestParseYAMLValid(t *testing.T) {
	raw := `
id: security-abuse
name: Security & Abuse
group: specialist
targets: both
mission: Find exploitable trust-boundary and input-handling flaws.
key_question: If I were actively trying to exploit or bypass this, how would I do it?
exclusions:
  - Do not report stylistic formatting nits.
activation_signals:
  - authentication
  - file paths
checklist:
  - Trace untrusted input across every trust boundary.
stage3_guidance: Focus on exploitability and concrete attack paths.
`
	c, err := charter.ParseYAML([]byte(raw))
	if err != nil {
		t.Fatalf("ParseYAML() unexpected error: %v", err)
	}
	if c.ID != "security-abuse" || c.Group != charter.GroupSpecialist || c.Targets != charter.TargetBoth {
		t.Fatalf("ParseYAML() parsed unexpected metadata: %+v", c)
	}
	if len(c.ActivationSignals) != 2 {
		t.Fatalf("ParseYAML() ActivationSignals len = %d, want 2", len(c.ActivationSignals))
	}
	if c.Stage3Guidance == "" {
		t.Fatalf("ParseYAML() expected non-empty Stage3Guidance")
	}
}

func TestParseYAMLRejectsInvalid(t *testing.T) {
	const validBase = `id: sample-charter
name: Sample Charter
group: core
targets: both
mission: Verify invariants.
key_question: What fails under adversarial input?
exclusions:
  - Style preferences.
checklist:
  - Check all boundaries.
`

	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "empty YAML",
			yaml: "",
		},
		{
			name: "whitespace only YAML",
			yaml: "   \n\t\n",
		},
		{
			name: "comment only YAML",
			yaml: "# just a comment\n# nothing else\n",
		},
		{
			name: "multi-document YAML",
			yaml: validBase + "---\n" + validBase,
		},
		{
			name: "unknown YAML field",
			yaml: validBase + "unexpected_field: true\n",
		},
		{
			name: "invalid id slug uppercase underscore",
			yaml: strings.Replace(validBase, "id: sample-charter", "id: Upper_Case", 1),
		},
		{
			name: "empty id",
			yaml: strings.Replace(validBase, "id: sample-charter", "id: \"\"", 1),
		},
		{
			name: "invalid group",
			yaml: strings.Replace(validBase, "group: core", "group: generalist", 1),
		},
		{
			name: "empty group",
			yaml: strings.Replace(validBase, "group: core", "group: \"\"", 1),
		},
		{
			name: "invalid targets",
			yaml: strings.Replace(validBase, "targets: both", "targets: all", 1),
		},
		{
			name: "empty targets",
			yaml: strings.Replace(validBase, "targets: both", "targets: \"\"", 1),
		},
		{
			name: "missing name",
			yaml: strings.Replace(validBase, "name: Sample Charter\n", "", 1),
		},
		{
			name: "missing mission",
			yaml: strings.Replace(validBase, "mission: Verify invariants.\n", "", 1),
		},
		{
			name: "missing key_question",
			yaml: strings.Replace(validBase, "key_question: What fails under adversarial input?\n", "", 1),
		},
		{
			name: "empty exclusions",
			yaml: strings.Replace(validBase, "exclusions:\n  - Style preferences.\n", "exclusions: []\n", 1),
		},
		{
			name: "blank item in exclusions",
			yaml: strings.Replace(validBase, "  - Style preferences.\n", "  - Style preferences.\n  - \"   \"\n", 1),
		},
		{
			name: "empty checklist",
			yaml: strings.Replace(validBase, "checklist:\n  - Check all boundaries.\n", "checklist: []\n", 1),
		},
		{
			name: "blank item in checklist",
			yaml: strings.Replace(validBase, "  - Check all boundaries.\n", "  - Check all boundaries.\n  - \"\t\"\n", 1),
		},
		{
			name: "blank item in activation_signals",
			yaml: validBase + "activation_signals:\n  - diff\n  - \"  \"\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := charter.ParseYAML([]byte(tc.yaml))
			if err == nil {
				t.Fatalf("ParseYAML(%s) succeeded, want secerr.ErrValidation", tc.name)
			}
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("ParseYAML(%s) error = %v, want errors.Is(_, secerr.ErrValidation)", tc.name, err)
			}
		})
	}
}

func TestSelect(t *testing.T) {
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins() unexpected error: %v", err)
	}

	extractIDs := func(cs []charter.Charter) []string {
		ids := make([]string, len(cs))
		for i, c := range cs {
			ids[i] = c.ID
		}
		return ids
	}

	t.Run("default BAR returns 5 core charters including test-integrity", func(t *testing.T) {
		got, err := charter.Select(builtins, "bar", nil)
		if err != nil {
			t.Fatalf("Select(bar, nil) unexpected error: %v", err)
		}
		want := []string{
			"intent-requirements",
			"ruleset-compliance",
			"architecture-anti-sprawl",
			"hostile-generalist",
			"test-integrity",
		}
		if !reflect.DeepEqual(extractIDs(got), want) {
			t.Fatalf("Select(bar, nil) = %v, want %v", extractIDs(got), want)
		}
	})

	t.Run("default CAR returns all 5 charters", func(t *testing.T) {
		got, err := charter.Select(builtins, "car", []string{})
		if err != nil {
			t.Fatalf("Select(car, []) unexpected error: %v", err)
		}
		want := []string{
			"intent-requirements",
			"ruleset-compliance",
			"architecture-anti-sprawl",
			"hostile-generalist",
			"test-integrity",
		}
		if !reflect.DeepEqual(extractIDs(got), want) {
			t.Fatalf("Select(car, []) = %v, want %v", extractIDs(got), want)
		}
	})

	t.Run("invalid or empty mode fails with ErrValidation", func(t *testing.T) {
		for _, mode := range []string{"", "BAR", "CAR", "invalid"} {
			_, err := charter.Select(builtins, mode, nil)
			if !errors.Is(err, secerr.ErrValidation) {
				t.Errorf("Select(mode=%q) error = %v, want secerr.ErrValidation", mode, err)
			}
		}
	})

	t.Run("explicit subset deduplicates and preserves builtin roster order", func(t *testing.T) {
		req := []string{"hostile-generalist", "intent-requirements", "hostile-generalist"}
		got, err := charter.Select(builtins, "bar", req)
		if err != nil {
			t.Fatalf("Select(bar, subset) unexpected error: %v", err)
		}
		want := []string{"intent-requirements", "hostile-generalist"}
		if !reflect.DeepEqual(extractIDs(got), want) {
			t.Fatalf("Select(bar, subset) = %v, want %v", extractIDs(got), want)
		}
	})

	t.Run("explicit CAR subset with test-integrity succeeds in roster order", func(t *testing.T) {
		req := []string{"test-integrity", "ruleset-compliance", "test-integrity"}
		got, err := charter.Select(builtins, "car", req)
		if err != nil {
			t.Fatalf("Select(car, subset) unexpected error: %v", err)
		}
		want := []string{"ruleset-compliance", "test-integrity"}
		if !reflect.DeepEqual(extractIDs(got), want) {
			t.Fatalf("Select(car, subset) = %v, want %v", extractIDs(got), want)
		}
	})

	t.Run("unknown or empty requested ID fails with ErrValidation", func(t *testing.T) {
		for _, req := range [][]string{
			{"does-not-exist"},
			{""},
			{"   "},
			{"intent-requirements", ""},
		} {
			_, err := charter.Select(builtins, "car", req)
			if !errors.Is(err, secerr.ErrValidation) {
				t.Errorf("Select(car, %v) error = %v, want secerr.ErrValidation", req, err)
			}
		}
	})

	t.Run("test-integrity explicitly requested in BAR mode succeeds in roster order", func(t *testing.T) {
		got, err := charter.Select(builtins, "bar", []string{"test-integrity", "intent-requirements"})
		if err != nil {
			t.Fatalf("Select(bar, [test-integrity, intent-requirements]) unexpected error: %v", err)
		}
		want := []string{"intent-requirements", "test-integrity"}
		if !reflect.DeepEqual(extractIDs(got), want) {
			t.Fatalf("Select(bar, [test-integrity, intent-requirements]) = %v, want %v", extractIDs(got), want)
		}
	})

	t.Run("code-only charter explicitly requested in BAR mode fails with ErrValidation", func(t *testing.T) {
		custom := append([]charter.Charter(nil), builtins...)
		custom = append(custom, charter.Charter{
			ID:          "code-only",
			Name:        "Code Only",
			Group:       charter.GroupSpecialist,
			Targets:     charter.TargetCode,
			Mission:     "Check code only.",
			KeyQuestion: "Is the code sound?",
			Exclusions:  []string{"Specs."},
			Checklist:   []string{"Check code."},
		})
		_, err := charter.Select(custom, "bar", []string{"intent-requirements", "code-only"})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("Select(bar, [code-only]) error = %v, want secerr.ErrValidation", err)
		}
	})

	t.Run("spec-only charter compatibility", func(t *testing.T) {
		custom := append([]charter.Charter(nil), builtins...)
		custom = append(custom, charter.Charter{
			ID:          "spec-only",
			Name:        "Spec Only",
			Group:       charter.GroupSpecialist,
			Targets:     charter.TargetSpec,
			Mission:     "Check spec clarity.",
			KeyQuestion: "Is the spec unambiguous?",
			Exclusions:  []string{"Code style."},
			Checklist:   []string{"Check requirements."},
		})

		// Empty requested defaults to GroupCore only (5 BAR / 5 CAR defaults).
		gotBAR, err := charter.Select(custom, "bar", nil)
		if err != nil {
			t.Fatalf("Select(custom, bar, nil) unexpected error: %v", err)
		}
		if len(gotBAR) != 5 {
			t.Fatalf("Select(custom, bar, nil) len = %d, want 5", len(gotBAR))
		}

		gotCAR, err := charter.Select(custom, "car", nil)
		if err != nil {
			t.Fatalf("Select(custom, car, nil) unexpected error: %v", err)
		}
		if len(gotCAR) != 5 {
			t.Fatalf("Select(custom, car, nil) len = %d, want 5", len(gotCAR))
		}

		// Non-empty requested delegates to SelectForTarget across all charters (including specialists).
		gotSpecOnly, err := charter.Select(custom, "bar", []string{"spec-only", "security-abuse"})
		if err != nil {
			t.Fatalf("Select(custom, bar, [spec-only, security-abuse]) unexpected error: %v", err)
		}
		wantExplicit := []string{"security-abuse", "spec-only"}
		if !reflect.DeepEqual(extractIDs(gotSpecOnly), wantExplicit) {
			t.Fatalf("Select(custom, bar, explicit) = %v, want %v", extractIDs(gotSpecOnly), wantExplicit)
		}

		if _, err := charter.Select(custom, "car", []string{"spec-only"}); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("Select(custom, car, [spec-only]) error = %v, want secerr.ErrValidation", err)
		}
	})
}

func TestSelectForTarget(t *testing.T) {
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins() unexpected error: %v", err)
	}
	catalog := append([]charter.Charter(nil), builtins...)
	catalog = append(catalog,
		charter.Charter{
			ID:          "spec-only",
			Name:        "Spec Only",
			Group:       charter.GroupSpecialist,
			Targets:     charter.TargetSpec,
			Mission:     "Check spec clarity.",
			KeyQuestion: "Is the spec unambiguous?",
			Exclusions:  []string{"Code style."},
			Checklist:   []string{"Check requirements."},
		},
		charter.Charter{
			ID:          "code-only",
			Name:        "Code Only",
			Group:       charter.GroupSpecialist,
			Targets:     charter.TargetCode,
			Mission:     "Check code only.",
			KeyQuestion: "Is the code sound?",
			Exclusions:  []string{"Specs."},
			Checklist:   []string{"Check code."},
		},
	)

	extractIDs := func(cs []charter.Charter) []string {
		ids := make([]string, len(cs))
		for i, c := range cs {
			ids[i] = c.ID
		}
		return ids
	}

	t.Run("bar+spec allows TargetBoth and TargetSpec, forbids TargetCode", func(t *testing.T) {
		got, err := charter.SelectForTarget(catalog, "bar", charter.TargetSpec, nil)
		if err != nil {
			t.Fatalf("SelectForTarget(bar, spec, nil) error: %v", err)
		}
		// 12 TargetBoth builtins + 1 TargetSpec = 13 (excludes code-only)
		if len(got) != 13 {
			t.Fatalf("SelectForTarget(bar, spec, nil) len = %d, want 13 (%v)", len(got), extractIDs(got))
		}
		if _, err := charter.SelectForTarget(catalog, "bar", charter.TargetSpec, []string{"test-integrity"}); err != nil {
			t.Fatalf("SelectForTarget(bar, spec, [test-integrity]) unexpected error: %v", err)
		}
		if _, err := charter.SelectForTarget(catalog, "bar", charter.TargetSpec, []string{"code-only"}); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("SelectForTarget(bar, spec, [code-only]) = %v, want ErrValidation", err)
		}
	})

	t.Run("bar+code allows only TargetBoth", func(t *testing.T) {
		got, err := charter.SelectForTarget(catalog, "bar", charter.TargetCode, nil)
		if err != nil {
			t.Fatalf("SelectForTarget(bar, code, nil) error: %v", err)
		}
		// 12 TargetBoth builtins only
		if len(got) != 12 {
			t.Fatalf("SelectForTarget(bar, code, nil) len = %d, want 12", len(got))
		}
		if _, err := charter.SelectForTarget(catalog, "bar", charter.TargetCode, []string{"test-integrity"}); err != nil {
			t.Fatalf("SelectForTarget(bar, code, [test-integrity]) unexpected error: %v", err)
		}
		for _, bad := range []string{"code-only", "spec-only"} {
			if _, err := charter.SelectForTarget(catalog, "bar", charter.TargetCode, []string{bad}); !errors.Is(err, secerr.ErrValidation) {
				t.Errorf("SelectForTarget(bar, code, [%s]) = %v, want ErrValidation", bad, err)
			}
		}
	})

	t.Run("car+spec allows TargetBoth and TargetSpec, forbids TargetCode", func(t *testing.T) {
		got, err := charter.SelectForTarget(catalog, "car", charter.TargetSpec, []string{"spec-only", "security-abuse", "test-integrity"})
		if err != nil {
			t.Fatalf("SelectForTarget(car, spec, explicit) error: %v", err)
		}
		want := []string{"test-integrity", "security-abuse", "spec-only"}
		if !reflect.DeepEqual(extractIDs(got), want) {
			t.Fatalf("SelectForTarget(car, spec, explicit) = %v, want %v", extractIDs(got), want)
		}
		if _, err := charter.SelectForTarget(catalog, "car", charter.TargetSpec, []string{"code-only"}); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("SelectForTarget(car, spec, [code-only]) = %v, want ErrValidation", err)
		}
	})

	t.Run("car+code allows TargetBoth and TargetCode, forbids TargetSpec", func(t *testing.T) {
		got, err := charter.SelectForTarget(catalog, "car", charter.TargetCode, nil)
		if err != nil {
			t.Fatalf("SelectForTarget(car, code, nil) error: %v", err)
		}
		// All 12 builtins + code-only = 13, excluding spec-only
		if len(got) != 13 {
			t.Fatalf("SelectForTarget(car, code, nil) len = %d, want 13", len(got))
		}
		if _, err := charter.SelectForTarget(catalog, "car", charter.TargetCode, []string{"spec-only"}); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("SelectForTarget(car, code, [spec-only]) = %v, want ErrValidation", err)
		}
	})

	t.Run("invalid mode or targetKind returns ErrValidation", func(t *testing.T) {
		if _, err := charter.SelectForTarget(catalog, "auto", charter.TargetSpec, nil); !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("SelectForTarget(auto, spec) = %v, want ErrValidation", err)
		}
		if _, err := charter.SelectForTarget(catalog, "car", charter.TargetBoth, nil); !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("SelectForTarget(car, both) = %v, want ErrValidation", err)
		}
		if _, err := charter.SelectForTarget(catalog, "car", charter.TargetKind(""), nil); !errors.Is(err, secerr.ErrValidation) {
			t.Errorf("SelectForTarget(car, empty) = %v, want ErrValidation", err)
		}
	})
}

func TestLoadRepoCharters(t *testing.T) {
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins() unexpected error: %v", err)
	}

	validCharterYAML := func(id string) string {
		return fmt.Sprintf(`id: %s
name: Custom %s
group: specialist
targets: both
mission: Check custom domain invariants for %s.
key_question: Does %s violate domain constraints?
exclusions:
  - Do not report style nits.
activation_signals:
  - %s
checklist:
  - Verify custom invariants.
`, id, id, id, id, id)
	}

	writeTestFile := func(t *testing.T, p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	createDirLink := func(t *testing.T, targetDir, linkPath string) {
		t.Helper()
		if runtime.GOOS == "windows" {
			cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("mklink /J %s %s failed: %v (%s)", linkPath, targetDir, err, string(out))
			}
			return
		}
		if err := os.Symlink(targetDir, linkPath); err != nil {
			t.Fatalf("os.Symlink(%s, %s) failed: %v", targetDir, linkPath, err)
		}
	}

	t.Run("missing .skeptics returns nil, nil", func(t *testing.T) {
		repoDir := t.TempDir()
		got, err := charter.LoadRepoCharters(repoDir, builtins)
		if err != nil {
			t.Fatalf("LoadRepoCharters(missing) unexpected error: %v", err)
		}
		if got != nil {
			t.Fatalf("LoadRepoCharters(missing) = %v, want nil", got)
		}
	})

	t.Run("missing .skeptics/charters returns nil, nil", func(t *testing.T) {
		repoDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repoDir, ".skeptics"), 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := charter.LoadRepoCharters(repoDir, builtins)
		if err != nil {
			t.Fatalf("LoadRepoCharters(missing charters dir) unexpected error: %v", err)
		}
		if got != nil {
			t.Fatalf("LoadRepoCharters(missing charters dir) = %v, want nil", got)
		}
	})

	t.Run("valid custom charters sorted by ID ascending and skips README.md", func(t *testing.T) {
		repoDir := t.TempDir()
		chartersDir := filepath.Join(repoDir, ".skeptics", "charters")
		writeTestFile(t, filepath.Join(chartersDir, "z-last.yaml"), validCharterYAML("zeta-domain"))
		writeTestFile(t, filepath.Join(chartersDir, "a-first.yaml"), validCharterYAML("alpha-domain"))
		writeTestFile(t, filepath.Join(chartersDir, "README.md"), "# Custom Charters\n")

		got, err := charter.LoadRepoCharters(repoDir, builtins)
		if err != nil {
			t.Fatalf("LoadRepoCharters(valid) unexpected error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("LoadRepoCharters(valid) len = %d, want 2", len(got))
		}
		if got[0].ID != "alpha-domain" || got[1].ID != "zeta-domain" {
			t.Fatalf("LoadRepoCharters(valid) IDs = [%s, %s], want [alpha-domain, zeta-domain]", got[0].ID, got[1].ID)
		}
		for _, c := range got {
			if c.Source != charter.SourceRepo {
				t.Errorf("repo charter %q Source = %q, want %q", c.ID, c.Source, charter.SourceRepo)
			}
		}
	})

	t.Run("builtin ID collision rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "override.yaml"), validCharterYAML("security-abuse"))
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("builtin collision err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("duplicate repo ID rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "one.yaml"), validCharterYAML("dup-domain"))
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "two.yaml"), validCharterYAML("dup-domain"))
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("duplicate repo ID err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("reserved adjudicator ID rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "adj.yaml"), validCharterYAML("adjudicator"))
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("reserved adjudicator err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("group core rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		coreYAML := strings.Replace(validCharterYAML("escalated-core"), "group: specialist", "group: core", 1)
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "core.yaml"), coreYAML)
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("group core err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("untrusted source field rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		spoofed := validCharterYAML("spoof-source") + "source: builtin\n"
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "spoof.yaml"), spoofed)
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("untrusted source field err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("empty and comment-only yaml rejected", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			content string
		}{
			{"empty", ""},
			{"comment-only", "# just a comment\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				repoDir := t.TempDir()
				writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "bad.yaml"), tc.content)
				_, err := charter.LoadRepoCharters(repoDir, builtins)
				if !errors.Is(err, secerr.ErrTrustBoundary) {
					t.Fatalf("%s yaml err = %v, want ErrTrustBoundary", tc.name, err)
				}
			})
		}
	})

	t.Run("regular file .skeptics rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFile(t, filepath.Join(repoDir, ".skeptics"), "not a directory\n")
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("regular file .skeptics err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("regular file .skeptics/charters rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters"), "not a directory\n")
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("regular file .skeptics/charters err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("symlinked .skeptics dir rejected", func(t *testing.T) {
		outer := t.TempDir()
		outsideDir := filepath.Join(outer, "outside-skeptics")
		writeTestFile(t, filepath.Join(outsideDir, "charters", "c.yaml"), validCharterYAML("escaped-domain"))
		repoDir := filepath.Join(outer, "repo")
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		createDirLink(t, outsideDir, filepath.Join(repoDir, ".skeptics"))

		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("symlinked .skeptics err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("NTFS junction or symlink .skeptics/charters dir rejected", func(t *testing.T) {
		outer := t.TempDir()
		outsideCharters := filepath.Join(outer, "outside-charters")
		writeTestFile(t, filepath.Join(outsideCharters, "c.yaml"), validCharterYAML("junction-domain"))
		repoDir := filepath.Join(outer, "repo")
		if err := os.MkdirAll(filepath.Join(repoDir, ".skeptics"), 0o755); err != nil {
			t.Fatal(err)
		}
		createDirLink(t, outsideCharters, filepath.Join(repoDir, ".skeptics", "charters"))

		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("junction .skeptics/charters err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("leaf symlink .yaml rejected", func(t *testing.T) {
		outer := t.TempDir()
		outsideFile := filepath.Join(outer, "outside.yaml")
		writeTestFile(t, outsideFile, validCharterYAML("leaf-link"))
		repoDir := filepath.Join(outer, "repo")
		chartersDir := filepath.Join(repoDir, ".skeptics", "charters")
		if err := os.MkdirAll(chartersDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideFile, filepath.Join(chartersDir, "link.yaml")); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("file symlink creation unavailable on Windows: %v", err)
			}
			t.Fatalf("os.Symlink failed: %v", err)
		}

		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("leaf symlink .yaml err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("subdirectory inside .skeptics/charters rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repoDir, ".skeptics", "charters", "nested"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("subdirectory inside charters err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("file exceeding 64 KiB rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		oversized := validCharterYAML("too-big") + "# " + strings.Repeat("x", int(safeyaml.DefaultMaxUntrustedBytes)+1) + "\n"
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "big.yaml"), oversized)
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf(">64KiB file err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("alias bomb rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		bomb := "id: alias-bomb\nname: Bomb\ngroup: specialist\ntargets: both\nmission: Boom.\nkey_question: Boom?\n" +
			"exclusions:\n  - &a [\"x\",\"x\",\"x\"]\nchecklist:\n  - *a\n"
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "bomb.yaml"), bomb)
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("alias bomb err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("multi-doc YAML rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		multi := validCharterYAML("doc-one") + "---\n" + validCharterYAML("doc-two")
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "multi.yaml"), multi)
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("multi-doc YAML err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("unknown YAML field rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		unknown := validCharterYAML("unknown-field") + "extra_key: forbidden\n"
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "unknown.yaml"), unknown)
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf("unknown YAML field err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("more than 32 dir entries rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		chartersDir := filepath.Join(repoDir, ".skeptics", "charters")
		for i := 0; i < 33; i++ {
			writeTestFile(t, filepath.Join(chartersDir, fmt.Sprintf("note-%02d.txt", i)), "noop\n")
		}
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf(">32 dir entries err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("more than 20 yaml files rejected", func(t *testing.T) {
		repoDir := t.TempDir()
		chartersDir := filepath.Join(repoDir, ".skeptics", "charters")
		for i := 0; i < 21; i++ {
			id := fmt.Sprintf("custom-%02d", i)
			writeTestFile(t, filepath.Join(chartersDir, id+".yaml"), validCharterYAML(id))
		}
		_, err := charter.LoadRepoCharters(repoDir, builtins)
		if !errors.Is(err, secerr.ErrTrustBoundary) {
			t.Fatalf(">20 yaml files err = %v, want ErrTrustBoundary", err)
		}
	})

	t.Run("repo-local targets copy specialist loads cleanly", func(t *testing.T) {
		repoDir := t.TempDir()
		copyYAML := strings.Replace(validCharterYAML("house-style-copy"), "targets: both", "targets: copy", 1)
		writeTestFile(t, filepath.Join(repoDir, ".skeptics", "charters", "house-style.yaml"), copyYAML)
		got, err := charter.LoadRepoCharters(repoDir, builtins)
		if err != nil {
			t.Fatalf("LoadRepoCharters(targets: copy) unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("LoadRepoCharters(targets: copy) len = %d, want 1", len(got))
		}
		if got[0].ID != "house-style-copy" || got[0].Targets != charter.TargetCopy || got[0].Source != charter.SourceRepo {
			t.Fatalf("loaded repo copy charter = %+v, want id=house-style-copy targets=copy source=repo", got[0])
		}
	})
}

func TestCopyDomainMismatch(t *testing.T) {
	cases := []struct {
		charterTargets charter.TargetKind
		targetKind     charter.TargetKind
		want           bool
	}{
		{charter.TargetCopy, charter.TargetCopy, false},
		{charter.TargetCopy, charter.TargetCode, true},
		{charter.TargetCopy, charter.TargetSpec, true},
		{charter.TargetCopy, charter.TargetBoth, true},
		{charter.TargetCopy, charter.TargetKind(""), true},
		{charter.TargetBoth, charter.TargetCopy, true},
		{charter.TargetCode, charter.TargetCopy, true},
		{charter.TargetSpec, charter.TargetCopy, true},
		{charter.TargetKind(""), charter.TargetCopy, true},
		{charter.TargetBoth, charter.TargetCode, false},
		{charter.TargetBoth, charter.TargetSpec, false},
		{charter.TargetBoth, charter.TargetKind(""), false},
	}
	for _, tc := range cases {
		if got := charter.CopyDomainMismatch(tc.charterTargets, tc.targetKind); got != tc.want {
			t.Errorf("CopyDomainMismatch(%q, %q) = %v, want %v", tc.charterTargets, tc.targetKind, got, tc.want)
		}
	}
}

func TestBuiltinCopyChartersInvariantsAndIsolation(t *testing.T) {
	builtins, err := charter.LoadBuiltins()
	if err != nil {
		t.Fatalf("LoadBuiltins() error: %v", err)
	}

	byID := make(map[string]charter.Charter, len(builtins))
	for _, c := range builtins {
		byID[c.ID] = c
	}

	t.Run("compatible matrix isolates all 12 targets:both from TargetCopy and all 7 targets:copy from TargetCode/TargetSpec", func(t *testing.T) {
		bothCount := 0
		copyCount := 0
		for _, c := range builtins {
			switch c.Targets {
			case charter.TargetBoth:
				bothCount++
				for _, mode := range []string{"bar", "car"} {
					if c.CompatibleWith(mode, charter.TargetCopy) {
						t.Errorf("code/spec charter %q must NOT be compatible with (%s, copy)", c.ID, mode)
					}
				}
			case charter.TargetCopy:
				copyCount++
				for _, mode := range []string{"bar", "car"} {
					if !c.CompatibleWith(mode, charter.TargetCopy) {
						t.Errorf("copy charter %q must be compatible with (%s, copy)", c.ID, mode)
					}
					if c.CompatibleWith(mode, charter.TargetCode) {
						t.Errorf("copy charter %q must NOT be compatible with (%s, code)", c.ID, mode)
					}
					if c.CompatibleWith(mode, charter.TargetSpec) {
						t.Errorf("copy charter %q must NOT be compatible with (%s, spec)", c.ID, mode)
					}
				}
			default:
				t.Errorf("unexpected builtin charter %q Targets = %q", c.ID, c.Targets)
			}
		}
		if bothCount != 12 || copyCount != 7 {
			t.Fatalf("builtin target counts: both=%d copy=%d, want 12/7", bothCount, copyCount)
		}
	})

	t.Run("SelectForTarget isolates TargetCopy and rejects reverse and mixed lists", func(t *testing.T) {
		for _, mode := range []string{"bar", "car"} {
			got, err := charter.SelectForTarget(builtins, mode, charter.TargetCopy, nil)
			if err != nil {
				t.Fatalf("SelectForTarget(%s, copy, nil) error: %v", mode, err)
			}
			if len(got) != 7 {
				t.Fatalf("SelectForTarget(%s, copy, nil) len = %d, want 7", mode, len(got))
			}
			for _, c := range got {
				if c.Targets != charter.TargetCopy {
					t.Errorf("SelectForTarget(%s, copy, nil) leaked non-copy charter %q (targets=%q)", mode, c.ID, c.Targets)
				}
			}

			// Reverse: copy charter requested against code or spec fails closed.
			for _, badTarget := range []charter.TargetKind{charter.TargetCode, charter.TargetSpec} {
				if _, err := charter.SelectForTarget(builtins, mode, badTarget, []string{"copy-ai-tells"}); !errors.Is(err, secerr.ErrValidation) {
					t.Errorf("SelectForTarget(%s, %s, [copy-ai-tells]) = %v, want ErrValidation", mode, badTarget, err)
				}
			}

			// Forward: code/spec charter requested against copy fails closed.
			if _, err := charter.SelectForTarget(builtins, mode, charter.TargetCopy, []string{"security-abuse"}); !errors.Is(err, secerr.ErrValidation) {
				t.Errorf("SelectForTarget(%s, copy, [security-abuse]) = %v, want ErrValidation", mode, err)
			}

			// Mixed lists fail closed under copy, spec, and code.
			for _, tk := range []charter.TargetKind{charter.TargetCopy, charter.TargetSpec, charter.TargetCode} {
				if _, err := charter.SelectForTarget(builtins, mode, tk, []string{"copy-ai-tells", "security-abuse"}); !errors.Is(err, secerr.ErrValidation) {
					t.Errorf("SelectForTarget(%s, %s, mixed) = %v, want ErrValidation", mode, tk, err)
				}
			}
		}
	})

	t.Run("copy-ai-tells content invariants", func(t *testing.T) {
		c, ok := byID["copy-ai-tells"]
		if !ok {
			t.Fatalf("missing copy-ai-tells builtin")
		}
		combined := strings.ToLower(c.Mission + "\n" + c.KeyQuestion + "\n" +
			strings.Join(c.Checklist, "\n") + "\n" + strings.Join(c.Exclusions, "\n") + "\n" + c.Stage3Guidance)

		requiredSubstrings := []string{
			"tier 3",
			"tier 1",
			"style guide",
			"aggregated",
			"---",
			"front-matter",
			"table separator",
			"code span",
			"command flag",
			"not x, but y",
			"rule-of-three",
			"buzzword",
			"cliché",
			"filler",
			"hype",
			"performative",
			"faux-analysis",
			"metronomic",
			"bullet-brain",
			"hedged",
		}
		for _, sub := range requiredSubstrings {
			if !strings.Contains(combined, sub) {
				t.Errorf("copy-ai-tells missing required content substring %q", sub)
			}
		}
	})

	t.Run("copy-prose-craft excludes dismissing mandated copy-ai-tells findings in Stage 3", func(t *testing.T) {
		c, ok := byID["copy-prose-craft"]
		if !ok {
			t.Fatalf("missing copy-prose-craft builtin")
		}
		exclusions := strings.Join(c.Exclusions, "\n")
		if !strings.Contains(exclusions, "copy-ai-tells") || !strings.Contains(exclusions, "Stage 3") {
			t.Errorf("copy-prose-craft exclusions must preserve copy-ai-tells findings in Stage 3; got %v", c.Exclusions)
		}
	})

	t.Run("copy specialists activation signals are pairwise token-disjoint", func(t *testing.T) {
		specialists := []string{
			"copy-commercial-viability",
			"copy-interactive-game",
			"copy-hostile-reader",
		}
		for i := 0; i < len(specialists); i++ {
			ci, ok := byID[specialists[i]]
			if !ok {
				t.Fatalf("missing specialist %q", specialists[i])
			}
			for j := i + 1; j < len(specialists); j++ {
				cj, ok := byID[specialists[j]]
				if !ok {
					t.Fatalf("missing specialist %q", specialists[j])
				}
				for _, sigI := range ci.ActivationSignals {
					normI := strings.ToLower(strings.TrimSpace(sigI))
					wordsI := strings.Fields(normI)
					for _, sigJ := range cj.ActivationSignals {
						normJ := strings.ToLower(strings.TrimSpace(sigJ))
						wordsJ := strings.Fields(normJ)
						if normI == normJ {
							t.Errorf("duplicate signal %q between %q and %q", sigI, ci.ID, cj.ID)
						}
						if len(wordsI) == 1 && !strings.HasSuffix(normI, "/") {
							for _, w := range wordsJ {
								if w == normI {
									t.Errorf("single-word signal %q (%s) overlaps multi-word signal %q (%s)", sigI, ci.ID, sigJ, cj.ID)
								}
							}
						}
						if len(wordsJ) == 1 && !strings.HasSuffix(normJ, "/") {
							for _, w := range wordsI {
								if w == normJ {
									t.Errorf("single-word signal %q (%s) overlaps multi-word signal %q (%s)", sigJ, cj.ID, sigI, ci.ID)
								}
							}
						}
					}
				}
			}
		}
	})
}
