package charter_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/charter"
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
	}

	if len(got) != len(wantOrder) {
		t.Fatalf("LoadBuiltins() returned %d charters, want %d", len(got), len(wantOrder))
	}

	seen := make(map[string]struct{}, len(got))
	gotOrder := make([]string, 0, len(got))
	byID := make(map[string]charter.Charter, len(got))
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
		if c.Group != charter.GroupCore {
			t.Errorf("builtin charter %q has group %q, want %q", c.ID, c.Group, charter.GroupCore)
		}
	}

	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("LoadBuiltins() roster order = %v, want %v", gotOrder, wantOrder)
	}

	if strings.TrimSpace(byID["hostile-generalist"].Stage3Guidance) == "" {
		t.Errorf("hostile-generalist must carry non-empty Stage3Guidance")
	}

	if byID["test-integrity"].Targets != charter.TargetCode {
		t.Errorf("test-integrity Targets = %q, want %q", byID["test-integrity"].Targets, charter.TargetCode)
	}

	for _, id := range []string{"intent-requirements", "ruleset-compliance", "architecture-anti-sprawl", "hostile-generalist"} {
		if byID[id].Targets != charter.TargetBoth {
			t.Errorf("builtin charter %q Targets = %q, want %q", id, byID[id].Targets, charter.TargetBoth)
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

	t.Run("default BAR returns 4 charters excluding test-integrity", func(t *testing.T) {
		got, err := charter.Select(builtins, "bar", nil)
		if err != nil {
			t.Fatalf("Select(bar, nil) unexpected error: %v", err)
		}
		want := []string{
			"intent-requirements",
			"ruleset-compliance",
			"architecture-anti-sprawl",
			"hostile-generalist",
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

	t.Run("test-integrity explicitly requested in BAR mode fails with ErrValidation", func(t *testing.T) {
		_, err := charter.Select(builtins, "bar", []string{"intent-requirements", "test-integrity"})
		if !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("Select(bar, [test-integrity]) error = %v, want secerr.ErrValidation", err)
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

		if _, err := charter.Select(custom, "car", []string{"spec-only"}); !errors.Is(err, secerr.ErrValidation) {
			t.Fatalf("Select(custom, car, [spec-only]) error = %v, want secerr.ErrValidation", err)
		}
	})
}
