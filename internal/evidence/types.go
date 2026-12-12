package evidence

import (
	"fmt"
	"os"
	"sync"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// Mode selects the isolation policy for Stage 1 evidence staging.
type Mode string

const (
	// ModeBAR (Blind Adversarial Review) stages only explicit targets, diff,
	// task, and rules with zero repo context or ambient discovery.
	ModeBAR Mode = "bar"
	// ModeCAR (Contextual Adversarial Review) adds repo context.md files and
	// surrounding repo files in deterministic touched-dir priority order.
	ModeCAR Mode = "car"
)

// Validate verifies that m is a supported staging mode.
func (m Mode) Validate() error {
	switch m {
	case ModeBAR, ModeCAR:
		return nil
	default:
		return fmt.Errorf("%w: invalid staging mode %q (expected %q or %q)", secerr.ErrValidation, m, ModeBAR, ModeCAR)
	}
}

// Role identifiers recorded in Manifest.StagedFiles.
const (
	RoleTask    = "task"
	RoleRules   = "rules"
	RoleDiff    = "diff"
	RoleTarget  = "target"
	RoleContext = "context"
	RoleRepo    = "repo"
	RoleSection = "section"
)

func isPrimaryRole(role string) bool {
	switch role {
	case RoleTask, RoleRules, RoleDiff, RoleTarget:
		return true
	default:
		return false
	}
}

// Caps defines decoupled on-disk staging limits and inline packing budgets.
type Caps struct {
	MaxStagedFiles      int
	MaxFileBytes        int64
	TargetMaxFileBytes  int64
	MaxDiffBytes        int64
	MaxTotalStagedBytes int64
	MaxInlineBytes      int64
}

// DefaultCaps returns the standard M1 staging and inline byte limits.
func DefaultCaps() Caps {
	return Caps{
		MaxStagedFiles:      500,
		MaxFileBytes:        512 << 10, // 512 KiB
		MaxDiffBytes:        4 << 20,   // 4 MiB
		MaxTotalStagedBytes: 16 << 20,  // 16 MiB
		MaxInlineBytes:      512 << 10, // 512 KiB
	}
}

func (c Caps) withDefaults() (Caps, error) {
	def := DefaultCaps()
	if c.MaxStagedFiles < 0 || c.MaxFileBytes < 0 || c.TargetMaxFileBytes < 0 || c.MaxDiffBytes < 0 || c.MaxTotalStagedBytes < 0 || c.MaxInlineBytes < 0 {
		return Caps{}, fmt.Errorf("%w: staging caps must not be negative", secerr.ErrValidation)
	}
	if c.MaxStagedFiles == 0 {
		c.MaxStagedFiles = def.MaxStagedFiles
	}
	if c.MaxFileBytes == 0 {
		c.MaxFileBytes = def.MaxFileBytes
	}
	if c.MaxDiffBytes == 0 {
		c.MaxDiffBytes = def.MaxDiffBytes
	}
	if c.MaxTotalStagedBytes == 0 {
		c.MaxTotalStagedBytes = def.MaxTotalStagedBytes
	}
	if c.MaxInlineBytes == 0 {
		c.MaxInlineBytes = def.MaxInlineBytes
	}
	return c, nil
}

func (c Caps) effectiveTargetMaxFileBytes() int64 {
	if c.TargetMaxFileBytes > 0 {
		return c.TargetMaxFileBytes
	}
	return c.MaxFileBytes
}

// RootPolicy configures optional root-directory containment enforcement for
// linked git worktrees whose parent repository resides outside RepoRoot.
// When Enforce is true and Roots is empty, git layout validation fails closed
// with secerr.ErrTrustBoundary.
type RootPolicy struct {
	Enforce bool
	Roots   []string
}

// StageRequest describes the inputs for Stage().
type StageRequest struct {
	Mode              Mode
	RepoRoot          string
	Targets           []string
	DiffSpec          string
	Task              string
	TaskFile          string
	Rules             []string
	FocusPaths        []string
	ExtraExcludeGlobs []string
	Caps              Caps
	RootPolicy        RootPolicy
}

// StagedFile records metadata for a single file written into the staged workspace.
type StagedFile struct {
	RelPath        string
	Role           string
	Bytes          int64
	Redactions     int
	DisplayPath    string
	ExposeInPrompt bool
}

// PromptSource returns the sanitized display path safe to include in LLM
// prompts (InlinePack and BuildManifestSummary) when ExposeInPrompt is true.
func (sf StagedFile) PromptSource() (string, bool) {
	if sf.ExposeInPrompt && sf.DisplayPath != "" {
		return sf.DisplayPath, true
	}
	return "", false
}

// ExcludedItem records a file or path skipped during staging and why.
type ExcludedItem struct {
	Path   string
	Reason string
}

// Manifest summarizes everything staged, excluded, redacted, or truncated.
type Manifest struct {
	Mode        Mode
	StagedFiles []StagedFile
	Excluded    []ExcludedItem
	Truncations []string
	Warnings    []string
	TotalBytes  int64
}

// InlinePackResult is the output of StagedWorkspace.InlinePack.
type InlinePackResult struct {
	Text      string
	Nonce     string
	Bytes     int64
	Truncated bool
	Warnings  []string
}

// StagedWorkspace represents an immutable, read-only staged evidence directory.
// It is safe for concurrent read-only access after Stage() returns.
type StagedWorkspace struct {
	Dir      string
	Mode     Mode
	Manifest Manifest

	defaultMaxInlineBytes int64
	closeMu               sync.Mutex
	closed                bool
}

// MaxInlineBytes returns the effective inline byte budget configured for this
// staged workspace (falling back to DefaultCaps().MaxInlineBytes when unset).
func (w *StagedWorkspace) MaxInlineBytes() int64 {
	if w != nil && w.defaultMaxInlineBytes > 0 {
		return w.defaultMaxInlineBytes
	}
	return DefaultCaps().MaxInlineBytes
}

// Close restores writable permissions top-down and removes the staged workspace
// directory. Close is idempotent and safe to call multiple times.
func (w *StagedWorkspace) Close() error {
	if w == nil {
		return nil
	}
	w.closeMu.Lock()
	defer w.closeMu.Unlock()
	if w.closed || w.Dir == "" {
		w.closed = true
		return nil
	}
	if err := cleanupWorkspaceDir(w.Dir); err != nil {
		return err
	}
	w.closed = true
	return nil
}

func cleanupWorkspaceDir(dir string) error {
	if dir == "" {
		return nil
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	if err := makeWritableForCleanup(dir); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("restore writable perms on %q: %w", dir, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove staged workspace %q: %w", dir, err)
	}
	return nil
}
