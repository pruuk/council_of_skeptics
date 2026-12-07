package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pruuk/council_of_skeptics/internal/report"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

func TestMCPFlagValidation(t *testing.T) {
	t.Run("help returns nil", func(t *testing.T) {
		r := newTestRunner(t)
		var stdout, stderr bytes.Buffer
		if err := r.Run(context.Background(), []string{"mcp", "--help"}, &stdout, &stderr); err != nil {
			t.Fatalf("expected nil on --help, got %v", err)
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout on --help, got %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "max-concurrent-reviews") {
			t.Fatalf("expected usage on stderr, got %q", stderr.String())
		}
	})

	nonExistent := filepath.Join(t.TempDir(), "does-not-exist")
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "negative max-concurrent-reviews",
			args: []string{"mcp", "--max-concurrent-reviews", "-1"},
		},
		{
			name: "non-existent root",
			args: []string{"mcp", "--root", nonExistent},
		},
		{
			name: "unexpected positional arg",
			args: []string{"mcp", "unexpected"},
		},
		{
			name: "unknown flag",
			args: []string{"mcp", "--no-such-flag"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(t)
			var stdout, stderr bytes.Buffer
			err := r.Run(context.Background(), tc.args, &stdout, &stderr)
			if err == nil {
				t.Fatalf("expected validation error, got nil")
			}
			if !errors.Is(err, secerr.ErrValidation) {
				t.Fatalf("expected ErrValidation, got %v", err)
			}
			if got := secerr.ExitCode(err); got != 2 {
				t.Fatalf("expected exit code 2, got %d (err=%v)", got, err)
			}
		})
	}
}

func isolatedSubprocessEnv(t *testing.T) []string {
	t.Helper()
	isoHome := t.TempDir()
	isoXDG := filepath.Join(isoHome, "xdg")
	isoAppData := filepath.Join(isoHome, "appdata")
	if err := os.MkdirAll(isoXDG, 0o755); err != nil {
		t.Fatalf("mkdir isoXDG: %v", err)
	}
	if err := os.MkdirAll(isoAppData, 0o755); err != nil {
		t.Fatalf("mkdir isoAppData: %v", err)
	}

	var env []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if strings.HasPrefix(upper, "SKEPTICS_") {
			continue
		}
		switch upper {
		case "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "APPDATA":
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"HOME="+isoHome,
		"USERPROFILE="+isoHome,
		"XDG_CONFIG_HOME="+isoXDG,
		"APPDATA="+isoAppData,
	)
	return env
}

func TestMCPSubprocessStdioSmoke(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	targetPRD := filepath.Join(repoRoot, "docs", "prd.md")
	if _, err := os.Stat(targetPRD); err != nil {
		t.Fatalf("expected target %q to exist: %v", targetPRD, err)
	}

	binName := "skeptics"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)

	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, "../../cmd/skeptics")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}

	cmd := exec.Command(binPath, "mcp", "--root", repoRoot)
	cmd.Env = isolatedSubprocessEnv(t)

	client := mcp.NewClient(&mcp.Implementation{
		Name:    "skeptics-smoke-test",
		Version: "1.0.0",
	}, nil)

	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect to skeptics mcp subprocess: %v", err)
	}

	closed := false
	defer func() {
		if !closed {
			_ = session.Close()
		}
	}()

	// 1. tools/list
	listRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list failed: %v", err)
	}
	gotTools := map[string]bool{}
	for _, tool := range listRes.Tools {
		gotTools[tool.Name] = true
	}
	for _, want := range []string{"skeptics_review", "skeptics_estimate", "skeptics_list_charters", "skeptics_probe"} {
		if !gotTools[want] {
			t.Fatalf("tools/list missing %q (got: %v)", want, gotTools)
		}
	}

	// 2. skeptics_list_charters
	chartersRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_list_charters",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("skeptics_list_charters RPC failed: %v", err)
	}
	if chartersRes.IsError {
		t.Fatalf("skeptics_list_charters returned tool error: %v", firstTextContent(t, chartersRes))
	}
	var chartersOut service.ListChartersResult
	if err := json.Unmarshal([]byte(firstTextContent(t, chartersRes)), &chartersOut); err != nil {
		t.Fatalf("unmarshal skeptics_list_charters: %v", err)
	}
	if len(chartersOut.Charters) != 12 {
		t.Fatalf("expected 12 built-in charters, got %d", len(chartersOut.Charters))
	}

	// 3. skeptics_estimate
	estRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "skeptics_estimate",
		Arguments: map[string]any{
			"profile": "ci",
			"mode":    "bar",
			"targets": []string{targetPRD},
		},
	})
	if err != nil {
		t.Fatalf("skeptics_estimate RPC failed: %v", err)
	}
	if estRes.IsError {
		t.Fatalf("skeptics_estimate returned tool error: %v", firstTextContent(t, estRes))
	}
	var estOut EstimateJSON
	if err := json.Unmarshal([]byte(firstTextContent(t, estRes)), &estOut); err != nil {
		t.Fatalf("unmarshal skeptics_estimate: %v", err)
	}
	if estOut.Mode != "bar" {
		t.Fatalf("expected estimate mode bar, got %q", estOut.Mode)
	}

	// 4. skeptics_review
	revRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "skeptics_review",
		Arguments: map[string]any{
			"profile":      "ci",
			"mode":         "bar",
			"targets":      []string{targetPRD},
			"include_json": true,
		},
	})
	if err != nil {
		t.Fatalf("skeptics_review RPC failed: %v", err)
	}
	if revRes.IsError {
		t.Fatalf("skeptics_review returned tool error: %v", firstTextContent(t, revRes))
	}
	if len(revRes.Content) != 2 {
		t.Fatalf("expected 2 content blocks when include_json=true, got %d", len(revRes.Content))
	}
	mdBlock, ok := revRes.Content[0].(*mcp.TextContent)
	if !ok || strings.TrimSpace(mdBlock.Text) == "" {
		t.Fatalf("expected non-empty Markdown TextContent block 0, got %#v", revRes.Content[0])
	}
	jsonBlock, ok := revRes.Content[1].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent block 1, got %#v", revRes.Content[1])
	}
	var jsonReport report.JSONReport
	if err := json.Unmarshal([]byte(jsonBlock.Text), &jsonReport); err != nil {
		t.Fatalf("unmarshal skeptics_review JSON block: %v", err)
	}
	if jsonReport.SchemaVersion != 1 {
		t.Fatalf("expected schema_version 1, got %d", jsonReport.SchemaVersion)
	}

	// 5. skeptics_probe
	probeRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "skeptics_probe",
		Arguments: map[string]any{
			"profile": "ci",
		},
	})
	if err != nil {
		t.Fatalf("skeptics_probe RPC failed: %v", err)
	}
	if probeRes.IsError {
		t.Fatalf("skeptics_probe returned tool error: %v", firstTextContent(t, probeRes))
	}
	var probeOut service.ProbeResult
	if err := json.Unmarshal([]byte(firstTextContent(t, probeRes)), &probeOut); err != nil {
		t.Fatalf("unmarshal skeptics_probe: %v", err)
	}
	if probeOut.Status != "ok" || probeOut.Mode != "bar" {
		t.Fatalf("unexpected probe output: %+v", probeOut)
	}

	// 6. Close session cleanly and ensure child exits with code 0 before t.TempDir() cleanup.
	closed = true
	if err := session.Close(); err != nil {
		t.Fatalf("session.Close returned error: %v", err)
	}
	if cmd.ProcessState == nil {
		t.Fatalf("expected child process to have exited on session.Close")
	}
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("expected child exit code 0, got %d", code)
	}
}

func firstTextContent(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatalf("expected non-empty tool result content")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected *mcp.TextContent, got %T", res.Content[0])
	}
	return tc.Text
}
