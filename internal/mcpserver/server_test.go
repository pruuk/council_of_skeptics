package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pruuk/council_of_skeptics/internal/config"
	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/report"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

func isolatedService() *service.Service {
	return &service.Service{
		LoadOptionsHook: func(opts *config.LoadOptions) {
			opts.DisableUserConfig = true
			opts.Getenv = func(string) string { return "" }
		},
	}
}

type testClientEnv struct {
	srv           *Server
	clientSession *mcp.ClientSession
	serverErrCh   chan error
	progressMu    sync.Mutex
	progressEvs   []*mcp.ProgressNotificationParams
}

func startInMemoryTestServer(t *testing.T, cfg Config, backend Backend) *testClientEnv {
	t.Helper()
	srv, err := NewServer(cfg, backend, io.Discard)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())

	env := &testClientEnv{
		srv:         srv,
		serverErrCh: make(chan error, 1),
	}

	go func() {
		env.serverErrCh <- srv.Run(ctx, serverTransport)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			env.progressMu.Lock()
			env.progressEvs = append(env.progressEvs, req.Params)
			env.progressMu.Unlock()
		},
	})

	cs, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		cancel()
		t.Fatalf("client.Connect failed: %v", err)
	}
	env.clientSession = cs

	t.Cleanup(func() {
		_ = cs.Close()
		cancel()
		select {
		case <-env.serverErrCh:
		case <-time.After(5 * time.Second):
			t.Errorf("server did not shut down within 5s")
		}
	})
	return env
}

func (e *testClientEnv) getProgress() []*mcp.ProgressNotificationParams {
	e.progressMu.Lock()
	defer e.progressMu.Unlock()
	out := make([]*mcp.ProgressNotificationParams, len(e.progressEvs))
	copy(out, e.progressEvs)
	return out
}

func firstText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatal("expected at least 1 content block, got 0")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected *mcp.TextContent, got %T", res.Content[0])
	}
	return tc.Text
}

type fakeBackend struct {
	validateErr  error
	modeFn       func(service.ModeCheckRequest) (evidence.Mode, error)
	reviewFn     func(context.Context, service.ReviewRequest, io.Writer) (service.ReviewOutput, error)
	estimateFn   func(context.Context, service.EstimateRequest, io.Writer) (service.EstimateJSON, error)
	probeFn      func(context.Context, service.ProbeRequest, io.Writer) (service.ProbeResult, error)
	listFn       func(service.ListChartersRequest) (service.ListChartersResult, error)
	reviewCalls  atomic.Int32
	estimateCalls atomic.Int32
}

func (f *fakeBackend) ValidateTrustedConfig(string) error { return f.validateErr }
func (f *fakeBackend) ResolveEffectiveMode(req service.ModeCheckRequest) (evidence.Mode, error) {
	if f.modeFn != nil {
		return f.modeFn(req)
	}
	return evidence.ModeBAR, nil
}
func (f *fakeBackend) Review(ctx context.Context, req service.ReviewRequest, stderr io.Writer) (service.ReviewOutput, error) {
	f.reviewCalls.Add(1)
	if f.reviewFn != nil {
		return f.reviewFn(ctx, req, stderr)
	}
	return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
}
func (f *fakeBackend) Estimate(ctx context.Context, req service.EstimateRequest, stderr io.Writer) (service.EstimateJSON, error) {
	f.estimateCalls.Add(1)
	if f.estimateFn != nil {
		return f.estimateFn(ctx, req, stderr)
	}
	return service.EstimateJSON{Mode: "bar", Provider: "mock"}, nil
}
func (f *fakeBackend) Probe(ctx context.Context, req service.ProbeRequest, stderr io.Writer) (service.ProbeResult, error) {
	if f.probeFn != nil {
		return f.probeFn(ctx, req, stderr)
	}
	return service.ProbeResult{Status: "ok", Mode: "bar", Provider: "mock", Delivery: "none"}, nil
}
func (f *fakeBackend) ListCharters(req service.ListChartersRequest) (service.ListChartersResult, error) {
	if f.listFn != nil {
		return f.listFn(req)
	}
	return service.ListChartersResult{Charters: []service.CharterSummary{}}, nil
}

func TestStartupValidation(t *testing.T) {
	svc := isolatedService()

	// Invalid --config (missing file).
	missingCfg := filepath.Join(t.TempDir(), "missing.yaml")
	if _, err := NewServer(Config{ConfigPath: missingCfg}, svc, io.Discard); err == nil {
		t.Fatal("expected error for missing --config")
	}

	// Bad --root (non-existent dir).
	if _, err := NewServer(Config{Roots: []string{filepath.Join(t.TempDir(), "nope")}}, svc, io.Discard); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for missing --root, got: %v", err)
	}

	// Negative --max-concurrent-reviews.
	if _, err := NewServer(Config{MaxConcurrentReviews: -1}, svc, io.Discard); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for negative MaxConcurrentReviews, got: %v", err)
	}

	// Nil backend.
	if _, err := NewServer(Config{}, nil, io.Discard); !errors.Is(err, secerr.ErrValidation) {
		t.Fatalf("expected ErrValidation for nil backend, got: %v", err)
	}
}

func TestToolsListSchemaAndForbiddenFields(t *testing.T) {
	env := startInMemoryTestServer(t, Config{}, &fakeBackend{})
	ctx := context.Background()

	t.Run("schema_inspection", func(t *testing.T) {
		listRes, err := env.clientSession.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("ListTools failed: %v", err)
		}

		expectedTools := map[string]bool{
			"skeptics_review":        false,
			"skeptics_start_review":  false,
			"skeptics_get_review":    false,
			"skeptics_cancel_review": false,
			"skeptics_estimate":      false,
			"skeptics_list_charters": false,
			"skeptics_probe":         false,
		}
		forbiddenProps := []string{"config", "task_file", "max_inline_bytes", "out", "json_out", "keep_stage", "fail_on"}

		for _, tool := range listRes.Tools {
			if _, ok := expectedTools[tool.Name]; !ok {
				t.Fatalf("unexpected tool %q", tool.Name)
			}
			expectedTools[tool.Name] = true

			schemaMap, ok := tool.InputSchema.(map[string]any)
			if !ok {
				t.Fatalf("tool %q InputSchema is %T, want map[string]any", tool.Name, tool.InputSchema)
			}
			if addProps, ok := schemaMap["additionalProperties"].(bool); !ok || addProps {
				t.Fatalf("tool %q InputSchema missing additionalProperties: false (got %#v)", tool.Name, schemaMap["additionalProperties"])
			}
			props, _ := schemaMap["properties"].(map[string]any)
			for _, forbidden := range forbiddenProps {
				if _, exists := props[forbidden]; exists {
					t.Fatalf("tool %q exposes forbidden property %q", tool.Name, forbidden)
				}
			}
			if tool.Name == "skeptics_list_charters" {
				modeProp, _ := props["mode"].(map[string]any)
				desc, _ := modeProp["description"].(string)
				if !strings.Contains(desc, "bar") || !strings.Contains(desc, "car") {
					t.Fatalf("skeptics_list_charters mode description should explicitly state bar/car, got: %q", desc)
				}
				tkProp, ok := props["target_kind"].(map[string]any)
				if !ok {
					t.Fatalf("skeptics_list_charters missing target_kind property")
				}
				wantTK := []any{"code", "spec", "copy"}
				if !reflect.DeepEqual(tkProp["enum"], wantTK) {
					t.Fatalf("skeptics_list_charters target_kind enum = %#v, want %#v", tkProp["enum"], wantTK)
				}
			}
			if tool.Name == "skeptics_get_review" {
				waitProp, _ := props["wait_seconds"].(map[string]any)
				desc, _ := waitProp["description"].(string)
				wantGuidance := "Poll skeptics_get_review again with wait_seconds=45 (Claude Code: stay <= 90 to avoid host auto-backgrounding; Antigravity: up to 120)."
				if !strings.Contains(desc, wantGuidance) {
					t.Fatalf("skeptics_get_review wait_seconds description missing guidance %q, got: %q", wantGuidance, desc)
				}
			}
			if tool.Name == "skeptics_start_review" || tool.Name == "skeptics_review" {
				rulesProp, _ := props["rules"].(map[string]any)
				desc, _ := rulesProp["description"].(string)
				if !strings.Contains(desc, "CAR") || !strings.Contains(desc, "plan") || !strings.Contains(desc, "spec") {
					t.Fatalf("%s rules description should mention passing plan/spec for CAR of planned work, got: %q", tool.Name, desc)
				}
				reportDirProp, ok := props["report_dir"].(map[string]any)
				if !ok {
					t.Fatalf("%s missing report_dir schema property", tool.Name)
				}
				if reportDirProp["type"] != "string" {
					t.Fatalf("%s report_dir type = %v, want string", tool.Name, reportDirProp["type"])
				}
				rdDesc, _ := reportDirProp["description"].(string)
				if !strings.Contains(strings.ToLower(rdDesc), "repo") {
					t.Fatalf("%s report_dir description should document repo-relative resolution, got: %q", tool.Name, rdDesc)
				}
			}
			if tool.Name == "skeptics_start_review" || tool.Name == "skeptics_review" || tool.Name == "skeptics_estimate" {
				kindProp, ok := props["kind"].(map[string]any)
				if !ok {
					t.Fatalf("%s missing kind schema property", tool.Name)
				}
				wantKinds := []any{"auto", "code", "spec", "copy"}
				if !reflect.DeepEqual(kindProp["enum"], wantKinds) {
					t.Fatalf("%s kind enum = %#v, want %#v", tool.Name, kindProp["enum"], wantKinds)
				}
			}
			if tool.Name == "skeptics_estimate" {
				lowerDesc := strings.ToLower(tool.Description)
				if !strings.Contains(lowerDesc, "zero-llm") || !strings.Contains(lowerDesc, "preflight") {
					t.Fatalf("skeptics_estimate description should mention zero-LLM preflight, got: %q", tool.Description)
				}
			}
		}
		for name, seen := range expectedTools {
			if !seen {
				t.Fatalf("expected tool %q in tools/list", name)
			}
		}
	})

	// Runtime tools/call passing forbidden unknown fields MUST be rejected.
	t.Run("runtime_forbidden_fields", func(t *testing.T) {
		for _, toolName := range []string{"skeptics_review", "skeptics_start_review"} {
			for _, forbidden := range []string{"config", "out", "task_file", "keep_stage"} {
				res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
					Name: toolName,
					Arguments: map[string]any{
						forbidden: "injected",
					},
				})
				if err == nil && (res == nil || !res.IsError) {
					t.Fatalf("%s: expected runtime rejection for forbidden field %q, got success: %+v", toolName, forbidden, res)
				}
			}
		}
		for _, toolName := range []string{"skeptics_get_review", "skeptics_cancel_review"} {
			res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
				Name: toolName,
				Arguments: map[string]any{
					"job_id":        "rev_abc",
					"unknown_field": "injected",
				},
			})
			if err == nil && (res == nil || !res.IsError) {
				t.Fatalf("%s: expected runtime rejection for unknown field, got success: %+v", toolName, res)
			}
		}
	})
}

func TestSkepticsReviewBARCARIncludeJSONAndProgress(t *testing.T) {
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte("# Design Spec\n\nAuth uses JWT with HS256.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	codePath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(codePath, []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := startInMemoryTestServer(t, Config{Roots: []string{dir}}, isolatedService())
	ctx := context.Background()

	// 1. BAR review with include_json: false -> 1 TextContent block + monotonic progress notifications.
	barParams := &mcp.CallToolParams{
		Name: "skeptics_review",
		Arguments: map[string]any{
			"targets":      []string{specPath},
			"mode":         "bar",
			"profile":      "ci",
			"include_json": false,
		},
	}
	barParams.SetProgressToken("tok-bar-1")

	res, err := env.clientSession.CallTool(ctx, barParams)
	if err != nil {
		t.Fatalf("BAR skeptics_review failed: %v", err)
	}
	if res.IsError {
		t.Fatalf("BAR skeptics_review returned tool error: %s", firstText(t, res))
	}
	if len(res.Content) != 1 {
		t.Fatalf("include_json=false expected 1 content block, got %d", len(res.Content))
	}
	if !strings.Contains(firstText(t, res), "# Skeptics' Council Review Report") {
		t.Fatalf("expected Markdown report header, got: %s", firstText(t, res))
	}

	evs := env.getProgress()
	if len(evs) < 4 {
		t.Fatalf("expected at least 4 progress notifications (stages 1,2,[3],4,5), got %d: %+v", len(evs), evs)
	}
	var prev float64
	for _, ev := range evs {
		if ev.ProgressToken != "tok-bar-1" {
			t.Fatalf("unexpected progress token: %v", ev.ProgressToken)
		}
		if ev.Total != 5 {
			t.Fatalf("expected total=5, got %v", ev.Total)
		}
		if ev.Progress <= prev {
			t.Fatalf("non-monotonic progress: %v <= %v", ev.Progress, prev)
		}
		prev = ev.Progress
	}
	if prev != 5 {
		t.Fatalf("expected final progress 5, got %v", prev)
	}

	// 2. CAR review with include_json: true -> 2 TextContent blocks (Markdown + schema_version: 1 JSON).
	carRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "skeptics_review",
		Arguments: map[string]any{
			"repo":         dir,
			"targets":      []string{codePath},
			"mode":         "car",
			"profile":      "ci",
			"include_json": true,
		},
	})
	if err != nil {
		t.Fatalf("CAR skeptics_review failed: %v", err)
	}
	if carRes.IsError {
		t.Fatalf("CAR skeptics_review returned tool error: %s", firstText(t, carRes))
	}
	if len(carRes.Content) != 2 {
		t.Fatalf("include_json=true expected 2 content blocks, got %d", len(carRes.Content))
	}
	jsonBlock, ok := carRes.Content[1].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected second block *mcp.TextContent, got %T", carRes.Content[1])
	}
	var parsed report.JSONReport
	if err := json.Unmarshal([]byte(jsonBlock.Text), &parsed); err != nil {
		t.Fatalf("failed to parse JSON report block: %v", err)
	}
	if parsed.SchemaVersion != report.SchemaVersion {
		t.Fatalf("schema_version = %d, want %d", parsed.SchemaVersion, report.SchemaVersion)
	}
	if parsed.Mode != "car" {
		t.Fatalf("mode = %q, want %q", parsed.Mode, "car")
	}
}

func TestSkepticsReviewProgressMonotonicStage3Skip(t *testing.T) {
	fb := &fakeBackend{
		reviewFn: func(_ context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			if req.OnProgress != nil {
				req.OnProgress(review.ProgressEvent{Stage: "stage1", Message: "staged"})
				req.OnProgress(review.ProgressEvent{Stage: "stage2", Message: "stage 2"})
				// Simulate duplicate/out-of-order emission (must be ignored by monotonic guard)
				req.OnProgress(review.ProgressEvent{Stage: "stage2", Message: "duplicate"})
				req.OnProgress(review.ProgressEvent{Stage: "stage1", Message: "out of order"})
				// Skip stage3 intentionally (0 findings / 1 charter)
				req.OnProgress(review.ProgressEvent{Stage: "stage4", Message: "adjudication"})
			}
			return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
		},
	}
	env := startInMemoryTestServer(t, Config{}, fb)

	params := &mcp.CallToolParams{
		Name:      "skeptics_review",
		Arguments: map[string]any{"mode": "bar"},
	}
	params.SetProgressToken("tok-skip3")

	res, err := env.clientSession.CallTool(context.Background(), params)
	if err != nil || res.IsError {
		t.Fatalf("CallTool failed: err=%v res=%+v", err, res)
	}

	want := []float64{1, 2, 4, 5}
	deadline := time.Now().Add(2 * time.Second)
	var evs []*mcp.ProgressNotificationParams
	for {
		evs = env.getProgress()
		if len(evs) >= len(want) || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(evs) != len(want) {
		t.Fatalf("got %d progress events, want %d (%v)", len(evs), len(want), want)
	}
	for i, w := range want {
		if evs[i].Progress != w {
			t.Fatalf("event[%d].Progress = %v, want %v", i, evs[i].Progress, w)
		}
	}
}

func TestSkepticsEstimateZeroLLMCalls(t *testing.T) {
	dir := t.TempDir()
	specPath := filepath.Join(dir, "plan.md")
	if err := os.WriteFile(specPath, []byte("# Implementation Plan\n\nAuth & database migration.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var llmCalls atomic.Int32
	svc := isolatedService()
	svc.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
		llmCalls.Add(1)
		return provider.New(cfg)
	}

	env := startInMemoryTestServer(t, Config{Roots: []string{dir}}, svc)
	res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "skeptics_estimate",
		Arguments: map[string]any{
			"targets": []string{specPath},
			"mode":    "bar",
			"profile": "ci",
		},
	})
	if err != nil {
		t.Fatalf("skeptics_estimate failed: %v", err)
	}
	if res.IsError {
		t.Fatalf("skeptics_estimate tool error: %s", firstText(t, res))
	}

	var est service.EstimateJSON
	if err := json.Unmarshal([]byte(firstText(t, res)), &est); err != nil {
		t.Fatalf("unmarshal EstimateJSON failed: %v", err)
	}
	if est.Mode != "bar" {
		t.Fatalf("est.Mode = %q, want bar", est.Mode)
	}
	if len(est.Selected) == 0 {
		t.Fatal("expected non-empty selected reviewers")
	}
	// Note: prepareReviewPanel constructs provider handle without invoking Invoke().
	// Verify zero Invoke() calls by using a panicking mock ResponseFunc.
	svc2 := isolatedService()
	svc2.ProviderFactory = func(cfg provider.ProviderConfig) (provider.Provider, error) {
		cfg.Provider = "mock"
		cfg.Mock = &provider.MockConfig{
			ResponseFunc: func(context.Context, provider.InvokeRequest) (string, error) {
				t.Error("LLM Invoke MUST NOT be called by skeptics_estimate")
				return "", errors.New("unexpected LLM call")
			},
		}
		return provider.New(cfg)
	}
	env2 := startInMemoryTestServer(t, Config{Roots: []string{dir}}, svc2)
	res2, err := env2.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "skeptics_estimate",
		Arguments: map[string]any{
			"targets": []string{specPath},
			"mode":    "bar",
			"profile": "ci",
		},
	})
	if err != nil || res2.IsError {
		t.Fatalf("skeptics_estimate zero-LLM check failed: err=%v res=%+v", err, res2)
	}
}

func TestSkepticsListChartersFilteringSuppressionAndRootGuard(t *testing.T) {
	allowedRoot := t.TempDir()
	outsideRepo := t.TempDir()

	// Create a valid CAR repo-local charter in allowedRoot/.skeptics/charters/custom.yaml.
	charterDir := filepath.Join(allowedRoot, ".skeptics", "charters")
	if err := os.MkdirAll(charterDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoCharterYAML := `id: repo-custom-audit
name: Repo Custom Audit
group: specialist
targets: code
mission: Verify repository custom invariants across code changes.
key_question: Does this code follow repo custom invariants?
exclusions:
  - Style preferences
activation_signals: []
checklist:
  - Check custom invariants
`
	if err := os.WriteFile(filepath.Join(charterDir, "custom.yaml"), []byte(repoCharterYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	env := startInMemoryTestServer(t, Config{Roots: []string{allowedRoot}}, isolatedService())
	ctx := context.Background()

	// 1. Built-ins only (19 charters).
	res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_list_charters",
		Arguments: map[string]any{},
	})
	if err != nil || res.IsError {
		t.Fatalf("list built-ins failed: err=%v res=%+v", err, res)
	}
	var listRes service.ListChartersResult
	if err := json.Unmarshal([]byte(firstText(t, res)), &listRes); err != nil {
		t.Fatal(err)
	}
	if len(listRes.Charters) != 19 {
		t.Fatalf("expected 19 built-in charters, got %d", len(listRes.Charters))
	}
	copyBuiltins := 0
	for _, c := range listRes.Charters {
		if strings.HasPrefix(c.ID, "copy-") {
			copyBuiltins++
		}
	}
	if copyBuiltins != 7 {
		t.Fatalf("expected 7 copy-* built-in charters in unfiltered list, got %d", copyBuiltins)
	}

	// 2. CAR repo charters loaded when repo is inside --root and mode is car.
	res, err = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_list_charters",
		Arguments: map[string]any{"repo": allowedRoot, "mode": "car"},
	})
	if err != nil || res.IsError {
		t.Fatalf("list CAR repo charters failed: err=%v res=%+v", err, res)
	}
	rawJSON := firstText(t, res)
	if strings.Contains(rawJSON, `"activation_signals": null`) {
		t.Fatalf("activation_signals serialized as null instead of []: %s", rawJSON)
	}
	var carList service.ListChartersResult
	if err := json.Unmarshal([]byte(rawJSON), &carList); err != nil {
		t.Fatal(err)
	}
	foundCustom := false
	for _, c := range carList.Charters {
		if c.ID == "repo-custom-audit" {
			foundCustom = true
			if c.ActivationSignals == nil {
				t.Fatal("expected non-nil ActivationSignals slice")
			}
		}
	}
	if !foundCustom {
		t.Fatal("expected repo-custom-audit charter in CAR list")
	}

	// 3. mode: "bar" suppresses repo charters.
	res, err = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_list_charters",
		Arguments: map[string]any{"repo": allowedRoot, "mode": "bar"},
	})
	if err != nil || res.IsError {
		t.Fatalf("list BAR failed: err=%v res=%+v", err, res)
	}
	if strings.Contains(firstText(t, res), "repo-custom-audit") {
		t.Fatal("repo charter leaked when mode == bar")
	}

	// 4. Out-of-root repo rejected with [trust_boundary] EVEN WHEN mode == "bar".
	res, err = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_list_charters",
		Arguments: map[string]any{"repo": outsideRepo, "mode": "bar"},
	})
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	if !res.IsError || !strings.HasPrefix(firstText(t, res), "[trust_boundary]") {
		t.Fatalf("expected [trust_boundary] for out-of-root repo even in bar mode, got: %s", firstText(t, res))
	}

	// 5. Filtering by target_kind: "spec".
	res, err = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_list_charters",
		Arguments: map[string]any{"target_kind": "spec"},
	})
	if err != nil || res.IsError {
		t.Fatalf("list target_kind=spec failed: err=%v res=%+v", err, res)
	}
	var specList service.ListChartersResult
	if err := json.Unmarshal([]byte(firstText(t, res)), &specList); err != nil {
		t.Fatal(err)
	}
	if len(specList.Charters) == 0 {
		t.Fatal("expected spec-compatible charters")
	}
	for _, c := range specList.Charters {
		if c.Targets == "code" || c.Targets == "copy" {
			t.Fatalf("incompatible charter %q (targets=%q) returned for target_kind=spec", c.ID, c.Targets)
		}
	}

	// 5b. Filtering by target_kind: "copy".
	res, err = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_list_charters",
		Arguments: map[string]any{"target_kind": "copy"},
	})
	if err != nil || res.IsError {
		t.Fatalf("list target_kind=copy failed: err=%v res=%+v", err, res)
	}
	var copyList service.ListChartersResult
	if err := json.Unmarshal([]byte(firstText(t, res)), &copyList); err != nil {
		t.Fatal(err)
	}
	if len(copyList.Charters) != 7 {
		t.Fatalf("expected 7 copy charters for target_kind=copy, got %d", len(copyList.Charters))
	}
	for _, c := range copyList.Charters {
		if c.Targets != "copy" || !strings.HasPrefix(c.ID, "copy-") {
			t.Fatalf("non-copy charter %q (targets=%q) returned for target_kind=copy", c.ID, c.Targets)
		}
	}

	// 6. Trusted config default_mode: bar suppresses repo charters when mode == "".
	cfgPath := filepath.Join(t.TempDir(), "trusted.yaml")
	if err := os.WriteFile(cfgPath, []byte("default_mode: bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	envBarCfg := startInMemoryTestServer(t, Config{ConfigPath: cfgPath, Roots: []string{allowedRoot}}, isolatedService())
	res, err = envBarCfg.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_list_charters",
		Arguments: map[string]any{"repo": allowedRoot},
	})
	if err != nil || res.IsError {
		t.Fatalf("list with default_mode: bar failed: err=%v res=%+v", err, res)
	}
	if strings.Contains(firstText(t, res), "repo-custom-audit") {
		t.Fatal("repo charter leaked when trusted config has default_mode: bar and mode == \"\"")
	}
}

func TestSkepticsProbeBARCARAndAutoRejection(t *testing.T) {
	env := startInMemoryTestServer(t, Config{}, isolatedService())
	ctx := context.Background()

	// BAR (default when mode omitted).
	res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_probe",
		Arguments: map[string]any{"profile": "ci"},
	})
	if err != nil || res.IsError {
		t.Fatalf("probe BAR failed: err=%v res=%+v", err, res)
	}
	var barProbe service.ProbeResult
	if err := json.Unmarshal([]byte(firstText(t, res)), &barProbe); err != nil {
		t.Fatal(err)
	}
	if barProbe.Status != "ok" || barProbe.Mode != "bar" || barProbe.Delivery != "none" || barProbe.NonceVerified {
		t.Fatalf("unexpected BAR probe result: %+v", barProbe)
	}

	// CAR probe.
	res, err = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_probe",
		Arguments: map[string]any{"mode": "car", "profile": "ci"},
	})
	if err != nil || res.IsError {
		t.Fatalf("probe CAR failed: err=%v res=%+v", err, res)
	}
	var carProbe service.ProbeResult
	if err := json.Unmarshal([]byte(firstText(t, res)), &carProbe); err != nil {
		t.Fatal(err)
	}
	if carProbe.Status != "ok" || carProbe.Mode != "car" || carProbe.Delivery != "inline" || !carProbe.NonceVerified {
		t.Fatalf("unexpected CAR probe result: %+v", carProbe)
	}

	// "auto" rejected with [validation].
	res, err = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_probe",
		Arguments: map[string]any{"mode": "auto", "profile": "ci"},
	})
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	if !res.IsError || !strings.HasPrefix(firstText(t, res), "[validation]") {
		t.Fatalf("expected [validation] for probe mode=auto, got: %s", firstText(t, res))
	}
}

func TestOverrideBoundsAndSharedValidation(t *testing.T) {
	env := startInMemoryTestServer(t, Config{}, isolatedService())
	ctx := context.Background()

	cases := []struct {
		name string
		args map[string]any
	}{
		{"timeout_zero", map[string]any{"timeout": "0s"}},
		{"timeout_neg", map[string]any{"timeout": "-5s"}},
		{"timeout_ws", map[string]any{"timeout": "   "}},
		{"timeout_over_30m", map[string]any{"timeout": "31m"}},
		{"max_concurrency_0", map[string]any{"max_concurrency": 0}},
		{"max_concurrency_neg", map[string]any{"max_concurrency": -1}},
		{"max_concurrency_17", map[string]any{"max_concurrency": 17}},
		{"max_reviewers_0", map[string]any{"max_reviewers": 0}},
		{"max_reviewers_neg", map[string]any{"max_reviewers": -1}},
		{"max_reviewers_21", map[string]any{"max_reviewers": 21}},
		{"max_retries_neg", map[string]any{"max_retries": -1}},
		{"max_retries_6", map[string]any{"max_retries": 6}},
		{"provider_cli", map[string]any{"provider": "cli"}},
		{"profile_and_provider", map[string]any{"profile": "ci", "provider": "mock"}},
		{"invalid_model", map[string]any{"provider": "mock", "model": "-bad"}},
		{"blank_target", map[string]any{"targets": []string{"  "}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
				Name:      "skeptics_review",
				Arguments: tc.args,
			})
			if err != nil {
				t.Fatalf("unexpected protocol error: %v", err)
			}
			if !res.IsError {
				t.Fatalf("expected tool error for %s, got success", tc.name)
			}
			txt := firstText(t, res)
			if !strings.HasPrefix(txt, "[validation]") {
				t.Fatalf("expected [validation] prefix for %s, got: %s", tc.name, txt)
			}
		})
	}
}

func TestConcurrencyUnlimitedAndMaxConcurrentReviewsBusy(t *testing.T) {
	// 1. Default MaxConcurrentReviews: 0 allows 2 simultaneous skeptics_review calls.
	t.Run("unlimited_concurrent_reviews", func(t *testing.T) {
		entered := make(chan struct{}, 2)
		release := make(chan struct{})
		fb := &fakeBackend{
			reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				entered <- struct{}{}
				select {
				case <-release:
					return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
				case <-ctx.Done():
					return service.ReviewOutput{}, ctx.Err()
				}
			},
		}
		env := startInMemoryTestServer(t, Config{MaxConcurrentReviews: 0}, fb)

		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
					Name:      "skeptics_review",
					Arguments: map[string]any{"mode": "bar"},
				})
				if err != nil {
					errs <- err
					return
				}
				if res.IsError {
					errs <- fmt.Errorf("unexpected tool error: %s", firstText(t, res))
				}
			}()
		}

		// Both calls must enter concurrently before release.
		for i := 0; i < 2; i++ {
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("expected 2 concurrent reviews to run simultaneously under MaxConcurrentReviews=0")
			}
		}
		close(release)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent review failed: %v", err)
		}
	})

	// 2. MaxConcurrentReviews: 1 -> second review fails fast with [busy], while skeptics_estimate still succeeds.
	t.Run("capped_busy_and_estimate_unblocked", func(t *testing.T) {
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		fb := &fakeBackend{
			reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				entered <- struct{}{}
				select {
				case <-release:
					return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
				case <-ctx.Done():
					return service.ReviewOutput{}, ctx.Err()
				}
			},
		}
		env := startInMemoryTestServer(t, Config{MaxConcurrentReviews: 1}, fb)

		firstDone := make(chan *mcp.CallToolResult, 1)
		go func() {
			res, _ := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
				Name:      "skeptics_review",
				Arguments: map[string]any{"mode": "bar"},
			})
			firstDone <- res
		}()

		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("first review did not start")
		}

		// Second review fails fast with [busy].
		res2, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"mode": "bar"},
		})
		if err != nil {
			close(release)
			t.Fatalf("unexpected protocol error: %v", err)
		}
		if !res2.IsError || !strings.HasPrefix(firstText(t, res2), "[busy]") {
			close(release)
			t.Fatalf("expected [busy] error, got: %s", firstText(t, res2))
		}

		// skeptics_estimate MUST still succeed while review slot is held.
		estRes, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_estimate",
			Arguments: map[string]any{"mode": "bar"},
		})
		if err != nil || estRes.IsError {
			close(release)
			t.Fatalf("skeptics_estimate should not be blocked by review cap: err=%v res=%+v", err, estRes)
		}

		close(release)
		res1 := <-firstDone
		if res1 == nil || res1.IsError {
			t.Fatalf("first review failed: %+v", res1)
		}

		// Slot released: subsequent review succeeds.
		// Reset entered buffer so reviewFn won't block on send.
		fb.reviewFn = func(context.Context, service.ReviewRequest, io.Writer) (service.ReviewOutput, error) {
			return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
		}
		res3, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"mode": "bar"},
		})
		if err != nil || res3.IsError {
			t.Fatalf("review after slot release failed: err=%v res=%+v", err, res3)
		}
	})
}

func TestErrorMappingAll8CategoriesAndSessionStaysAlive(t *testing.T) {
	var currentErr error
	var mu sync.Mutex

	fb := &fakeBackend{
		reviewFn: func(context.Context, service.ReviewRequest, io.Writer) (service.ReviewOutput, error) {
			mu.Lock()
			err := currentErr
			mu.Unlock()
			return service.ReviewOutput{}, err
		},
	}
	env := startInMemoryTestServer(t, Config{}, fb)
	ctx := context.Background()

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"canceled_ctx", fmt.Errorf("aborted: %w", context.Canceled), "[canceled]"},
		{"canceled_interrupted", fmt.Errorf("sig: %w", secerr.ErrInterrupted), "[canceled]"},
		{"timeout_ctx", fmt.Errorf("dead: %w", context.DeadlineExceeded), "[timeout]"},
		{"timeout_provider", fmt.Errorf("slow: %w", provider.ErrTimeout), "[timeout]"},
		{"busy", ErrBusy, "[busy]"},
		{"trust_boundary", fmt.Errorf("escape: %w", secerr.ErrTrustBoundary), "[trust_boundary]"},
		{"isolation", fmt.Errorf("iso: %w", secerr.ErrIsolation), "[isolation]"},
		{"validation", fmt.Errorf("bad: %w", secerr.ErrValidation), "[validation]"},
		{"provider_rate_limited", fmt.Errorf("429: %w", provider.ErrRateLimited), "[provider]"},
		{"provider_semantic", &review.SemanticValidationError{Stage: "stage4", Cause: errors.New("overlap")}, "[provider]"},
		{"internal", errors.New("unexpected boom"), "[internal]"},
	}

	for _, tc := range cases {
		mu.Lock()
		currentErr = tc.err
		mu.Unlock()

		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"mode": "bar"},
		})
		if err != nil {
			t.Fatalf("%s: unexpected protocol error (session should stay alive): %v", tc.name, err)
		}
		if !res.IsError {
			t.Fatalf("%s: expected IsError=true", tc.name)
		}
		txt := firstText(t, res)
		if !strings.HasPrefix(txt, tc.want) {
			t.Fatalf("%s: got %q, want prefix %q", tc.name, txt, tc.want)
		}
	}

	// Confirm session is still alive after all errors.
	if _, err := env.clientSession.ListTools(ctx, nil); err != nil {
		t.Fatalf("session died after tool errors: %v", err)
	}
}

// TestShutdownWaitsForActiveHandlerCleanupBarrier verifies deterministically
// that Serve/Run does NOT return until an in-flight canceled tool handler has
// completed its deferred cleanup.
func TestShutdownWaitsForActiveHandlerCleanupBarrier(t *testing.T) {
	entered := make(chan struct{})
	allowCleanupFinish := make(chan struct{})
	var cleanupFinished atomic.Bool

	fb := &fakeBackend{
		reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			close(entered)
			<-ctx.Done()
			// Deterministic cleanup barrier: cleanup cannot complete until test releases it.
			<-allowCleanupFinish
			cleanupFinished.Store(true)
			return service.ReviewOutput{}, ctx.Err()
		},
	}

	srv, err := NewServer(Config{}, fb, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	srvCtx, cancelSrv := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- srv.Run(srvCtx, serverTransport)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "barrier-client", Version: "1.0.0"}, nil)
	cs, err := client.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		cancelSrv()
		t.Fatal(err)
	}
	defer cs.Close()

	go func() {
		_, _ = cs.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"mode": "bar"},
		})
	}()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		cancelSrv()
		close(allowCleanupFinish)
		t.Fatal("handler did not start")
	}

	// Cancel server context while handler cleanup is blocked on barrier.
	cancelSrv()

	// Serve/Run MUST NOT return while cleanupFinished is false.
	select {
	case err := <-srvDone:
		close(allowCleanupFinish)
		t.Fatalf("Server.Run returned before active handler cleanup completed (cleanupFinished=%v, err=%v)", cleanupFinished.Load(), err)
	case <-time.After(150 * time.Millisecond):
		// Expected: still waiting on activeHandlers.Wait().
	}

	// Release cleanup barrier; Server.Run must now return promptly with cleanupFinished == true.
	close(allowCleanupFinish)
	select {
	case err := <-srvDone:
		if !cleanupFinished.Load() {
			t.Fatal("cleanupFinished is false after Server.Run returned")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from Server.Run, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Server.Run did not return after cleanup barrier released")
	}
}

func TestServeBlockedPipeCancelAndCleanEOF(t *testing.T) {
	// 1. Blocked io.Pipe Reader unblocks promptly when ctx is canceled.
	t.Run("blocked_pipe_ctx_cancel", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer pw.Close()
		defer pr.Close()

		var stdout bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())

		done := make(chan error, 1)
		go func() {
			done <- Serve(ctx, Config{}, &fakeBackend{}, pr, &stdout, io.Discard)
		}()

		time.Sleep(50 * time.Millisecond)
		cancel()

		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Serve hung on blocked io.Pipe after ctx cancellation")
		}
	})

	// 2. Clean EOF on stdin returns nil when ctx is not canceled.
	t.Run("clean_eof_returns_nil", func(t *testing.T) {
		pr, pw := io.Pipe()
		var stdout bytes.Buffer
		done := make(chan error, 1)
		go func() {
			done <- Serve(context.Background(), Config{}, &fakeBackend{}, pr, &stdout, io.Discard)
		}()

		_ = pw.Close()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("expected nil on clean EOF, got: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Serve did not return on clean EOF")
		}
	})
}

func TestSkepticsEstimate_IncludesSignalContexts(t *testing.T) {
	dir := t.TempDir()
	specPath := filepath.Join(dir, "auth_spec.md")
	if err := os.WriteFile(specPath, []byte("# Auth Spec\nUses oauth and jwt.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := startInMemoryTestServer(t, Config{Roots: []string{dir}}, isolatedService())
	res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "skeptics_estimate",
		Arguments: map[string]any{
			"targets": []string{specPath},
			"profile": "ci",
		},
	})
	if err != nil {
		t.Fatalf("skeptics_estimate failed: %v", err)
	}
	if res.IsError {
		t.Fatalf("skeptics_estimate returned tool error: %s", firstText(t, res))
	}

	var est service.EstimateJSON
	if err := json.Unmarshal([]byte(firstText(t, res)), &est); err != nil {
		t.Fatalf("unmarshal EstimateJSON: %v\n%s", err, firstText(t, res))
	}
	if len(est.SignalContexts) != 2 {
		t.Fatalf("expected 2 signal_contexts (jwt, oauth), got %+v", est.SignalContexts)
	}
	if est.SignalContexts[0].Signal != "jwt" || est.SignalContexts[0].Kind != "content" ||
		est.SignalContexts[1].Signal != "oauth" || est.SignalContexts[1].Kind != "content" {
		t.Fatalf("unexpected signal_contexts: %+v", est.SignalContexts)
	}
}

func countMCPStagedFiles(t *testing.T, wsDir, subdir string) int {
	t.Helper()
	root := filepath.Join(wsDir, subdir)
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return 0
	}
	count := 0
	if err := filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			count++
		}
		return nil
	}); err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return count
}

func TestMCPPlanCARAndBARIsolationMatrix(t *testing.T) {
	repoDir := t.TempDir()
	specDir := t.TempDir()
	specPath := filepath.Join(specDir, "plan.md")
	if err := os.WriteFile(specPath, []byte("# Plan\n\nUpdate server.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(repoDir)

	// Verify tool descriptions mention Plan CAR auto-selection.
	t.Run("tool_descriptions_document_plan_car", func(t *testing.T) {
		env := startInMemoryTestServer(t, Config{}, &fakeBackend{})
		listRes, err := env.clientSession.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatalf("ListTools failed: %v", err)
		}
		for _, tool := range listRes.Tools {
			switch tool.Name {
			case "skeptics_review", "skeptics_start_review", "skeptics_estimate":
				if !strings.Contains(tool.Description, "Plan CAR") {
					t.Errorf("tool %q description should document Plan CAR auto-selection, got: %q", tool.Name, tool.Description)
				}
			}
		}
	})

	cases := []struct {
		name           string
		mode           string
		repo           *string
		wantErrPrefix  string
		wantMode       string
		wantTargetKind string
		wantRepoFiles  bool
	}{
		{
			name:           "auto + spec + explicit repo -> Plan CAR",
			mode:           "auto",
			repo:           &repoDir,
			wantMode:       "car",
			wantTargetKind: "spec",
			wantRepoFiles:  true,
		},
		{
			name:           "auto + spec + omitted repo -> BAR",
			mode:           "auto",
			repo:           nil,
			wantMode:       "bar",
			wantTargetKind: "spec",
			wantRepoFiles:  false,
		},
		{
			name:           "bar + spec + explicit repo -> BAR",
			mode:           "bar",
			repo:           &repoDir,
			wantMode:       "bar",
			wantTargetKind: "spec",
			wantRepoFiles:  false,
		},
		{
			name:           "car + spec + omitted repo -> CAR defaults to '.'",
			mode:           "car",
			repo:           nil,
			wantMode:       "car",
			wantTargetKind: "spec",
			wantRepoFiles:  true,
		},
		{
			name:          "car + whitespace repo -> [validation]",
			mode:          "car",
			repo:          func() *string { s := "   "; return &s }(),
			wantErrPrefix: "[validation]",
		},
		{
			name:          "bar + whitespace repo -> [validation]",
			mode:          "bar",
			repo:          func() *string { s := "   "; return &s }(),
			wantErrPrefix: "[validation]",
		},
	}

	for _, tc := range cases {
		t.Run("skeptics_estimate/"+tc.name, func(t *testing.T) {
			svc := isolatedService()
			var targetCount, repoCount int
			svc.OnWorkspace = func(wsDir string) {
				targetCount = countMCPStagedFiles(t, wsDir, "targets")
				repoCount = countMCPStagedFiles(t, wsDir, "repo")
			}
			env := startInMemoryTestServer(t, Config{Roots: []string{repoDir, specDir}}, svc)

			args := map[string]any{
				"targets": []string{specPath},
				"mode":    tc.mode,
				"profile": "ci",
			}
			if tc.repo != nil {
				args["repo"] = *tc.repo
			}

			res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
				Name:      "skeptics_estimate",
				Arguments: args,
			})
			if err != nil {
				t.Fatalf("skeptics_estimate protocol error: %v", err)
			}
			if tc.wantErrPrefix != "" {
				if !res.IsError || !strings.HasPrefix(firstText(t, res), tc.wantErrPrefix) {
					t.Fatalf("expected IsError with prefix %q, got IsError=%v text=%q", tc.wantErrPrefix, res.IsError, firstText(t, res))
				}
				return
			}
			if res.IsError {
				t.Fatalf("skeptics_estimate tool error: %s", firstText(t, res))
			}

			var est service.EstimateJSON
			if err := json.Unmarshal([]byte(firstText(t, res)), &est); err != nil {
				t.Fatalf("unmarshal EstimateJSON: %v", err)
			}
			if est.Mode != tc.wantMode {
				t.Fatalf("mode = %q, want %q", est.Mode, tc.wantMode)
			}
			if est.TargetKind != tc.wantTargetKind {
				t.Fatalf("target_kind = %q, want %q", est.TargetKind, tc.wantTargetKind)
			}
			if targetCount == 0 {
				t.Fatalf("expected RoleTarget > 0, got 0")
			}
			if tc.wantRepoFiles && repoCount == 0 {
				t.Fatalf("expected RoleRepo > 0, got 0")
			}
			if !tc.wantRepoFiles && repoCount != 0 {
				t.Fatalf("expected ZERO RoleRepo files, got %d", repoCount)
			}
		})

		t.Run("skeptics_review/"+tc.name, func(t *testing.T) {
			svc := isolatedService()
			var targetCount, repoCount int
			svc.OnWorkspace = func(wsDir string) {
				targetCount = countMCPStagedFiles(t, wsDir, "targets")
				repoCount = countMCPStagedFiles(t, wsDir, "repo")
			}
			env := startInMemoryTestServer(t, Config{Roots: []string{repoDir, specDir}}, svc)

			args := map[string]any{
				"targets":      []string{specPath},
				"mode":         tc.mode,
				"profile":      "ci",
				"charters":     []string{"intent-requirements"},
				"include_json": true,
			}
			if tc.repo != nil {
				args["repo"] = *tc.repo
			}

			res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
				Name:      "skeptics_review",
				Arguments: args,
			})
			if err != nil {
				t.Fatalf("skeptics_review protocol error: %v", err)
			}
			if tc.wantErrPrefix != "" {
				if !res.IsError || !strings.HasPrefix(firstText(t, res), tc.wantErrPrefix) {
					t.Fatalf("expected IsError with prefix %q, got IsError=%v text=%q", tc.wantErrPrefix, res.IsError, firstText(t, res))
				}
				return
			}
			if res.IsError {
				t.Fatalf("skeptics_review tool error: %s", firstText(t, res))
			}
			if len(res.Content) != 2 {
				t.Fatalf("expected 2 content blocks (MD + JSON), got %d", len(res.Content))
			}
			jsonBlock, ok := res.Content[1].(*mcp.TextContent)
			if !ok {
				t.Fatalf("expected 2nd block *mcp.TextContent, got %T", res.Content[1])
			}
			var jr report.JSONReport
			if err := json.Unmarshal([]byte(jsonBlock.Text), &jr); err != nil {
				t.Fatalf("unmarshal JSONReport: %v", err)
			}
			if jr.Mode != tc.wantMode {
				t.Fatalf("mode = %q, want %q", jr.Mode, tc.wantMode)
			}
			if jr.Estimate == nil || jr.Estimate.TargetKind != tc.wantTargetKind {
				t.Fatalf("estimate.target_kind = %+v, want %q", jr.Estimate, tc.wantTargetKind)
			}
			if targetCount == 0 {
				t.Fatalf("expected RoleTarget > 0, got 0")
			}
			if tc.wantRepoFiles && repoCount == 0 {
				t.Fatalf("expected RoleRepo > 0, got 0")
			}
			if !tc.wantRepoFiles && repoCount != 0 {
				t.Fatalf("expected ZERO RoleRepo files, got %d", repoCount)
			}
		})
	}

	// Also verify no-roots MCP server (where resolveAndCheckStagePaths does not pin BAR)
	// stays strictly BAR with zero RoleRepo files when repo is omitted under mode=auto.
	t.Run("no_roots/auto_spec_omitted_repo_stays_BAR", func(t *testing.T) {
		svc := isolatedService()
		var repoCount int
		svc.OnWorkspace = func(wsDir string) {
			repoCount = countMCPStagedFiles(t, wsDir, "repo")
		}
		env := startInMemoryTestServer(t, Config{}, svc)

		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"targets": []string{specPath},
				"mode":    "auto",
				"profile": "ci",
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_estimate failed: err=%v res=%+v", err, res)
		}
		var est service.EstimateJSON
		if err := json.Unmarshal([]byte(firstText(t, res)), &est); err != nil {
			t.Fatalf("unmarshal EstimateJSON: %v", err)
		}
		if est.Mode != "bar" {
			t.Fatalf("no-roots estimate mode = %q, want %q", est.Mode, "bar")
		}
		if repoCount != 0 {
			t.Fatalf("expected ZERO RoleRepo files, got %d", repoCount)
		}
	})
}

func runMCPGitHelper(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
}

func createMCPLinkedWorktreeFixture(t *testing.T) (parentRoot, wtRoot, parentRepo, wtDir string) {
	t.Helper()
	base := t.TempDir()
	parentRoot = filepath.Join(base, "parents-root")
	wtRoot = filepath.Join(base, "worktrees-root")
	if err := os.MkdirAll(parentRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	parentRepo = filepath.Join(parentRoot, "parent-repo")
	if err := os.MkdirAll(parentRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runMCPGitHelper(t, parentRepo, "init", "-b", "main")
	runMCPGitHelper(t, parentRepo, "config", "user.name", "Test")
	runMCPGitHelper(t, parentRepo, "config", "user.email", "test@example.com")
	runMCPGitHelper(t, parentRepo, "config", "core.autocrlf", "false")
	runMCPGitHelper(t, parentRepo, "config", "core.hooksPath", ".githooks")

	if err := os.WriteFile(filepath.Join(parentRepo, "app.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentRepo, "context.md"), []byte("# Context\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runMCPGitHelper(t, parentRepo, "add", ".")
	runMCPGitHelper(t, parentRepo, "commit", "-m", "initial")

	wtDir = filepath.Join(wtRoot, "wt-feature")
	runMCPGitHelper(t, parentRepo, "worktree", "add", "-b", "feature", wtDir)

	if err := os.WriteFile(filepath.Join(wtDir, "app.go"), []byte("package main\n\nfunc main() { println(\"wt\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runMCPGitHelper(t, wtDir, "add", "app.go")
	runMCPGitHelper(t, wtDir, "commit", "-m", "worktree change")

	return parentRoot, wtRoot, parentRepo, wtDir
}

func TestMCPLinkedWorktreeRootPolicy(t *testing.T) {
	parentRoot, wtRoot, _, wtDir := createMCPLinkedWorktreeFixture(t)

	cases := []struct {
		name             string
		roots            []string
		wantTrustFailure bool
	}{
		{
			name:             "worktree_and_parent_both_inside_roots",
			roots:            []string{wtRoot, parentRoot},
			wantTrustFailure: false,
		},
		{
			name:             "worktree_inside_root_parent_outside_root",
			roots:            []string{wtRoot},
			wantTrustFailure: true,
		},
	}

	tools := []string{"skeptics_estimate", "skeptics_review", "skeptics_start_review"}

	for _, tc := range cases {
		for _, toolName := range tools {
			t.Run(tc.name+"/"+toolName, func(t *testing.T) {
				svc := isolatedService()
				env := startInMemoryTestServer(t, Config{Roots: tc.roots}, svc)
				ctx := context.Background()

				args := map[string]any{
					"mode":     "car",
					"repo":     wtDir,
					"diff":     "HEAD~1..HEAD",
					"profile":  "ci",
					"charters": []string{"intent-requirements"},
				}

				res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
					Name:      toolName,
					Arguments: args,
				})
				if err != nil {
					t.Fatalf("%s protocol error: %v", toolName, err)
				}

				// For async skeptics_start_review, poll skeptics_get_review to terminal result/error.
				if toolName == "skeptics_start_review" && !res.IsError {
					var started startReviewResponse
					if err := json.Unmarshal([]byte(firstText(t, res)), &started); err != nil {
						t.Fatalf("unmarshal startReviewResponse: %v", err)
					}
					res, err = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
						Name: "skeptics_get_review",
						Arguments: map[string]any{
							"job_id":       started.JobID,
							"wait_seconds": 15,
						},
					})
					if err != nil {
						t.Fatalf("skeptics_get_review protocol error: %v", err)
					}
				}

				text := firstText(t, res)
				if tc.wantTrustFailure {
					if !res.IsError {
						t.Fatalf("%s: expected [trust_boundary] error for out-of-root parent repo, got success:\n%s", toolName, text)
					}
					if !strings.HasPrefix(text, "[trust_boundary]") || !strings.Contains(text, "outside allowed roots") || !strings.Contains(text, "--root") {
						t.Fatalf("%s: expected [trust_boundary] with 'outside allowed roots' and '--root' hint, got:\n%s", toolName, text)
					}
					return
				}

				if res.IsError {
					t.Fatalf("%s: expected success when both worktree and parent are inside --root, got error:\n%s", toolName, text)
				}
				switch toolName {
				case "skeptics_estimate":
					var est service.EstimateJSON
					if err := json.Unmarshal([]byte(text), &est); err != nil {
						t.Fatalf("unmarshal EstimateJSON: %v", err)
					}
					if est.Mode != "car" || !est.Metrics.HasDiff {
						t.Fatalf("unexpected estimate result: mode=%q has_diff=%v", est.Mode, est.Metrics.HasDiff)
					}
				default:
					if !strings.Contains(text, "# Skeptics' Council Review Report") {
						t.Fatalf("%s: expected Markdown report, got:\n%s", toolName, text)
					}
				}
			})
		}
	}
}

func TestMCPMultiPathRootAggregation(t *testing.T) {
	allowedRoot := t.TempDir()
	outsideDir := t.TempDir()

	outsideRepo := filepath.Join(outsideDir, "repo-out")
	if err := os.MkdirAll(outsideRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	t1 := filepath.Join(outsideDir, "t1.go")
	t2 := filepath.Join(outsideDir, "t2.go")
	r1 := filepath.Join(outsideDir, "rule1.md")
	for _, p := range []string{t1, t2, r1} {
		if err := os.WriteFile(p, []byte("content\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("aggregates_repo_targets_and_rules_in_one_error", func(t *testing.T) {
		fb := &modeTrackingBackend{modeToReturn: evidence.ModeCAR}
		env := startInMemoryTestServer(t, Config{Roots: []string{allowedRoot}}, fb)

		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"repo":    outsideRepo,
				"targets": []string{t1, t2},
				"rules":   []string{r1},
				"profile": "ci",
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if !res.IsError {
			t.Fatalf("expected error, got success: %s", firstText(t, res))
		}
		text := firstText(t, res)
		if !strings.HasPrefix(text, "[trust_boundary]") {
			t.Fatalf("expected [trust_boundary] prefix, got: %s", text)
		}
		for _, want := range []string{
			"repo:",
			"targets[0]:",
			"targets[1]:",
			"rules[0]:",
			"--root",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("aggregated error missing %q:\n%s", want, text)
			}
		}
		if fb.modeCalled {
			t.Fatal("ResolveEffectiveMode MUST NOT be called when explicit paths fail allowlist")
		}
	})

	t.Run("caps_12_out_of_root_targets_at_10_plus_2_more", func(t *testing.T) {
		fb := &modeTrackingBackend{modeToReturn: evidence.ModeCAR}
		env := startInMemoryTestServer(t, Config{Roots: []string{allowedRoot}}, fb)

		targets := make([]string, 12)
		for i := range targets {
			targets[i] = filepath.Join(outsideDir, fmt.Sprintf("file_%02d.go", i))
		}

		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"targets": targets,
				"profile": "ci",
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if !res.IsError {
			t.Fatalf("expected error, got success: %s", firstText(t, res))
		}
		text := firstText(t, res)
		if !strings.HasPrefix(text, "[trust_boundary]") {
			t.Fatalf("expected [trust_boundary] prefix, got: %s", text)
		}
		for i := 0; i < 10; i++ {
			want := fmt.Sprintf("targets[%d]:", i)
			if !strings.Contains(text, want) {
				t.Errorf("aggregated error missing %q:\n%s", want, text)
			}
		}
		for i := 10; i < 12; i++ {
			unwanted := fmt.Sprintf("targets[%d]:", i)
			if strings.Contains(text, unwanted) {
				t.Errorf("aggregated error should cap at 10 and omit %q:\n%s", unwanted, text)
			}
		}
		if !strings.Contains(text, "(+2 more)") {
			t.Errorf("aggregated error missing (+2 more):\n%s", text)
		}
		if !strings.Contains(text, "--root") {
			t.Errorf("aggregated error missing --root hint:\n%s", text)
		}
		if fb.modeCalled {
			t.Fatal("ResolveEffectiveMode MUST NOT be called when explicit paths fail allowlist")
		}
	})
}

func TestMCPFocusPathsForwarding(t *testing.T) {
	wantFocus := []string{"internal/web", "internal/questengine/engine.go"}

	var (
		mu              sync.Mutex
		gotStartFocus   []string
		gotReviewFocus  []string
		gotEstimateFocus []string
	)

	startDone := make(chan struct{}, 1)
	fb := &fakeBackend{
		reviewFn: func(_ context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			mu.Lock()
			if req.Task == "async-start" {
				gotStartFocus = append([]string(nil), req.FocusPaths...)
				select {
				case startDone <- struct{}{}:
				default:
				}
			} else {
				gotReviewFocus = append([]string(nil), req.FocusPaths...)
			}
			mu.Unlock()
			return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeCAR, Provider: "mock"}}, nil
		},
		estimateFn: func(_ context.Context, req service.EstimateRequest, _ io.Writer) (service.EstimateJSON, error) {
			mu.Lock()
			gotEstimateFocus = append([]string(nil), req.FocusPaths...)
			mu.Unlock()
			return service.EstimateJSON{Mode: "car", Provider: "mock"}, nil
		},
	}

	env := startInMemoryTestServer(t, Config{}, fb)
	ctx := context.Background()

	t.Run("skeptics_start_review", func(t *testing.T) {
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_start_review",
			Arguments: map[string]any{
				"mode":        "car",
				"task":        "async-start",
				"focus_paths": wantFocus,
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if res.IsError {
			t.Fatalf("skeptics_start_review returned tool error: %s", firstText(t, res))
		}
		select {
		case <-startDone:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for async review backend call")
		}
		mu.Lock()
		got := append([]string(nil), gotStartFocus...)
		mu.Unlock()
		if !reflect.DeepEqual(got, wantFocus) {
			t.Fatalf("skeptics_start_review FocusPaths = %v, want %v", got, wantFocus)
		}
	})

	t.Run("skeptics_review", func(t *testing.T) {
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_review",
			Arguments: map[string]any{
				"mode":        "car",
				"task":        "sync-review",
				"focus_paths": wantFocus,
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if res.IsError {
			t.Fatalf("skeptics_review returned tool error: %s", firstText(t, res))
		}
		mu.Lock()
		got := append([]string(nil), gotReviewFocus...)
		mu.Unlock()
		if !reflect.DeepEqual(got, wantFocus) {
			t.Fatalf("skeptics_review FocusPaths = %v, want %v", got, wantFocus)
		}
	})

	t.Run("skeptics_estimate", func(t *testing.T) {
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"mode":        "car",
				"focus_paths": wantFocus,
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if res.IsError {
			t.Fatalf("skeptics_estimate returned tool error: %s", firstText(t, res))
		}
		mu.Lock()
		got := append([]string(nil), gotEstimateFocus...)
		mu.Unlock()
		if !reflect.DeepEqual(got, wantFocus) {
			t.Fatalf("skeptics_estimate FocusPaths = %v, want %v", got, wantFocus)
		}
	})
}

func TestMCPKindForwarding(t *testing.T) {
	var (
		mu              sync.Mutex
		gotStartKind    string
		gotReviewKind   string
		gotEstimateKind string
	)

	startDone := make(chan struct{}, 1)
	fb := &fakeBackend{
		reviewFn: func(_ context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			mu.Lock()
			if req.Task == "async-start" {
				gotStartKind = req.Kind
				select {
				case startDone <- struct{}{}:
				default:
				}
			} else {
				gotReviewKind = req.Kind
			}
			mu.Unlock()
			return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
		},
		estimateFn: func(_ context.Context, req service.EstimateRequest, _ io.Writer) (service.EstimateJSON, error) {
			mu.Lock()
			gotEstimateKind = req.Kind
			mu.Unlock()
			return service.EstimateJSON{Mode: "bar", TargetKind: "copy", Provider: "mock"}, nil
		},
	}

	env := startInMemoryTestServer(t, Config{}, fb)
	ctx := context.Background()

	t.Run("skeptics_start_review", func(t *testing.T) {
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_start_review",
			Arguments: map[string]any{
				"kind": "copy",
				"task": "async-start",
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if res.IsError {
			t.Fatalf("skeptics_start_review returned tool error: %s", firstText(t, res))
		}
		select {
		case <-startDone:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for async review backend call")
		}
		mu.Lock()
		got := gotStartKind
		mu.Unlock()
		if got != "copy" {
			t.Fatalf("skeptics_start_review Kind = %q, want %q", got, "copy")
		}
	})

	t.Run("skeptics_review", func(t *testing.T) {
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_review",
			Arguments: map[string]any{
				"kind": "copy",
				"task": "sync-review",
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if res.IsError {
			t.Fatalf("skeptics_review returned tool error: %s", firstText(t, res))
		}
		mu.Lock()
		got := gotReviewKind
		mu.Unlock()
		if got != "copy" {
			t.Fatalf("skeptics_review Kind = %q, want %q", got, "copy")
		}
	})

	t.Run("skeptics_estimate", func(t *testing.T) {
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"kind": "copy",
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if res.IsError {
			t.Fatalf("skeptics_estimate returned tool error: %s", firstText(t, res))
		}
		mu.Lock()
		got := gotEstimateKind
		mu.Unlock()
		if got != "copy" {
			t.Fatalf("skeptics_estimate Kind = %q, want %q", got, "copy")
		}
	})
}

func TestMCPSectionBytesForwardingAndSinglePassOmitEmpty(t *testing.T) {
	var (
		mu                   sync.Mutex
		gotReviewSection     int64
		gotEstimateSection   int64
		gotStartEstSection   int64
		gotStartRevSection   int64
		startReviewCompleted = make(chan struct{}, 1)
	)

	fb := &fakeBackend{
		reviewFn: func(_ context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			mu.Lock()
			gotReviewSection = req.SectionMaxBytes
			gotStartRevSection = req.SectionMaxBytes
			mu.Unlock()
			select {
			case startReviewCompleted <- struct{}{}:
			default:
			}
			return service.ReviewOutput{
				Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"},
			}, nil
		},
		estimateFn: func(_ context.Context, req service.EstimateRequest, _ io.Writer) (service.EstimateJSON, error) {
			mu.Lock()
			gotEstimateSection = req.SectionMaxBytes
			gotStartEstSection = req.SectionMaxBytes
			mu.Unlock()
			return service.EstimateJSON{
				Mode:       "bar",
				TargetKind: "copy",
			}, nil
		},
	}

	env := startInMemoryTestServer(t, Config{}, fb)
	ctx := context.Background()

	t.Run("skeptics_review_forwards_section_bytes", func(t *testing.T) {
		mu.Lock()
		gotReviewSection = 0
		mu.Unlock()
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_review",
			Arguments: map[string]any{
				"kind":          "copy",
				"section_bytes": 16384,
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if res.IsError {
			t.Fatalf("skeptics_review tool error: %s", firstText(t, res))
		}
		mu.Lock()
		got := gotReviewSection
		mu.Unlock()
		if got != 16384 {
			t.Fatalf("skeptics_review SectionMaxBytes = %d, want 16384", got)
		}
	})

	t.Run("skeptics_start_review_forwards_section_bytes", func(t *testing.T) {
		mu.Lock()
		gotStartEstSection = 0
		gotStartRevSection = 0
		mu.Unlock()
		started := mustStartAsyncReview(t, env.clientSession, map[string]any{
			"kind":          "copy",
			"section_bytes": 16384,
		})
		select {
		case <-startReviewCompleted:
		case <-time.After(3 * time.Second):
			t.Fatal("async review did not complete")
		}
		// Drain job completion.
		_, _ = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": started.JobID, "wait_seconds": 5},
		})
		mu.Lock()
		gotEst := gotStartEstSection
		gotRev := gotStartRevSection
		mu.Unlock()
		if gotEst != 16384 {
			t.Fatalf("skeptics_start_review preflight Estimate SectionMaxBytes = %d, want 16384", gotEst)
		}
		if gotRev != 16384 {
			t.Fatalf("skeptics_start_review Review SectionMaxBytes = %d, want 16384", gotRev)
		}
	})

	t.Run("skeptics_estimate_forwards_section_bytes_and_omits_nil_sectioned", func(t *testing.T) {
		mu.Lock()
		gotEstimateSection = 0
		mu.Unlock()
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"kind":          "copy",
				"section_bytes": 16384,
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if res.IsError {
			t.Fatalf("skeptics_estimate tool error: %s", firstText(t, res))
		}
		mu.Lock()
		got := gotEstimateSection
		mu.Unlock()
		if got != 16384 {
			t.Fatalf("skeptics_estimate SectionMaxBytes = %d, want 16384", got)
		}
		var wire map[string]any
		if err := json.Unmarshal([]byte(firstText(t, res)), &wire); err != nil {
			t.Fatalf("unmarshal estimate JSON: %v", err)
		}
		if _, exists := wire["sectioned"]; exists {
			t.Fatalf("single-pass skeptics_estimate JSON must omit 'sectioned' key, got: %s", firstText(t, res))
		}
	})
}

func TestMCPProbeSchemaOmitsSectionBytesAndEstimatePopulatedSectionedRoundTrip(t *testing.T) {
	t.Run("probeInputSchema omits section_bytes while review and estimate include it", func(t *testing.T) {
		probeProps, _ := probeInputSchema()["properties"].(map[string]any)
		if _, exists := probeProps["section_bytes"]; exists {
			t.Fatalf("probeInputSchema must NOT contain section_bytes")
		}
		reviewProps, _ := reviewInputSchema()["properties"].(map[string]any)
		if _, exists := reviewProps["section_bytes"]; !exists {
			t.Fatalf("reviewInputSchema must contain section_bytes")
		}
		estimateProps, _ := estimateInputSchema()["properties"].(map[string]any)
		if _, exists := estimateProps["section_bytes"]; !exists {
			t.Fatalf("estimateInputSchema must contain section_bytes")
		}
	})

	t.Run("skeptics_estimate_populated_sectioned_round_trip", func(t *testing.T) {
		wantSec := &service.SectionedEstimateJSON{
			SectionCount:           2,
			SectionMaxBytes:        131072,
			TotalManuscriptBytes:   600000,
			TotalStage2Invocations: 6,
			WorstCaseAttempts:      36,
			TotalPlannedInputBytes: 1200000,
			Sections: []service.SectionEstimateItemJSON{
				{
					ID:        "S1",
					Label:     "Chapter 1",
					ByteCount: 300000,
					Slices:    []service.SectionSliceEstimateJSON{{RelPath: "novel.md", StartLine: 1, EndLine: 100}},
				},
				{
					ID:        "S2",
					Label:     "Chapter 2",
					ByteCount: 300000,
					Slices:    []service.SectionSliceEstimateJSON{{RelPath: "novel.md", StartLine: 101, EndLine: 200}},
				},
			},
			Assignments: []service.SectionAssignmentEstimateJSON{
				{
					CharterID:                     "copy-continuity-canon",
					SectionIDs:                    []string{"S1", "S2"},
					IncludesCrossSectionSynthesis: true,
				},
			},
			Guidance: "Sectioned copy review activated (oversized target file > 524288 bytes): ...",
		}

		fb := &fakeBackend{
			estimateFn: func(_ context.Context, _ service.EstimateRequest, _ io.Writer) (service.EstimateJSON, error) {
				return service.EstimateJSON{
					Mode:       "bar",
					TargetKind: "copy",
					Provider:   "mock",
					Sectioned:  wantSec,
				}, nil
			},
		}
		env := startInMemoryTestServer(t, Config{}, fb)
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_estimate",
			Arguments: map[string]any{"kind": "copy"},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if res.IsError {
			t.Fatalf("skeptics_estimate tool error: %s", firstText(t, res))
		}
		var got service.EstimateJSON
		if err := json.Unmarshal([]byte(firstText(t, res)), &got); err != nil {
			t.Fatalf("unmarshal estimate JSON: %v", err)
		}
		if !reflect.DeepEqual(got.Sectioned, wantSec) {
			t.Fatalf("wire Sectioned mismatch:\ngot:  %+v\nwant: %+v", got.Sectioned, wantSec)
		}
	})
}

func TestMCPLiteFlagForwardingAndSchemaExclusion(t *testing.T) {
	t.Run("probeInputSchema_omits_lite_while_review_and_estimate_include_it", func(t *testing.T) {
		probeProps, _ := probeInputSchema()["properties"].(map[string]any)
		if _, exists := probeProps["lite"]; exists {
			t.Fatalf("probeInputSchema must NOT contain lite")
		}
		reviewProps, _ := reviewInputSchema()["properties"].(map[string]any)
		liteRev, ok := reviewProps["lite"].(map[string]any)
		if !ok || liteRev["type"] != "boolean" {
			t.Fatalf("reviewInputSchema must contain boolean lite property, got %#v", reviewProps["lite"])
		}
		estimateProps, _ := estimateInputSchema()["properties"].(map[string]any)
		liteEst, ok := estimateProps["lite"].(map[string]any)
		if !ok || liteEst["type"] != "boolean" {
			t.Fatalf("estimateInputSchema must contain boolean lite property, got %#v", estimateProps["lite"])
		}
	})

	t.Run("lite_true_forwards_identically_across_start_review_review_and_estimate", func(t *testing.T) {
		var (
			mu                  sync.Mutex
			gotSyncReviewLite   bool
			gotStartEstLite     bool
			gotStartRevLite     bool
			gotEstimateLite     bool
			asyncDone           = make(chan struct{}, 1)
		)
		fb := &fakeBackend{
			reviewFn: func(_ context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				mu.Lock()
				gotSyncReviewLite = req.Lite
				gotStartRevLite = req.Lite
				mu.Unlock()
				select {
				case asyncDone <- struct{}{}:
				default:
				}
				return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock", Lite: req.Lite}}, nil
			},
			estimateFn: func(_ context.Context, req service.EstimateRequest, _ io.Writer) (service.EstimateJSON, error) {
				mu.Lock()
				gotStartEstLite = req.Lite
				gotEstimateLite = req.Lite
				mu.Unlock()
				return service.EstimateJSON{Mode: "bar", Provider: "mock", Lite: req.Lite, SkipStage3: req.Lite}, nil
			},
		}
		env := startInMemoryTestServer(t, Config{}, fb)
		ctx := context.Background()

		// 1. skeptics_review
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"mode": "bar", "lite": true},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_review(lite=true) failed: err=%v res=%+v", err, res)
		}
		mu.Lock()
		syncLite := gotSyncReviewLite
		mu.Unlock()
		if !syncLite {
			t.Fatalf("skeptics_review did not forward Lite=true")
		}
		// Drain asyncDone signal from sync review.
		select {
		case <-asyncDone:
		default:
		}

		// 2. skeptics_start_review (both preflight Estimate and async Review)
		mu.Lock()
		gotStartEstLite = false
		gotStartRevLite = false
		mu.Unlock()
		started := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar", "lite": true})
		select {
		case <-asyncDone:
		case <-time.After(3 * time.Second):
			t.Fatal("async review did not complete")
		}
		_, _ = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": started.JobID, "wait_seconds": 5},
		})
		mu.Lock()
		startEstLite := gotStartEstLite
		startRevLite := gotStartRevLite
		mu.Unlock()
		if !startEstLite {
			t.Fatalf("skeptics_start_review preflight Estimate did not receive Lite=true")
		}
		if !startRevLite {
			t.Fatalf("skeptics_start_review Review did not receive Lite=true")
		}

		// 3. skeptics_estimate
		mu.Lock()
		gotEstimateLite = false
		mu.Unlock()
		estRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_estimate",
			Arguments: map[string]any{"mode": "bar", "lite": true},
		})
		if err != nil || estRes.IsError {
			t.Fatalf("skeptics_estimate(lite=true) failed: err=%v res=%+v", err, estRes)
		}
		mu.Lock()
		estLite := gotEstimateLite
		mu.Unlock()
		if !estLite {
			t.Fatalf("skeptics_estimate did not forward Lite=true")
		}
	})
}

// TestMCP_RepoRelativeCollisionAndCWDFallbackWarning verifies end-to-end through
// real service staging that:
//   1. When a relative target and rule exist in both CWD and repo worktree under --root,
//      the worktree copy wins (verified by reading staged files via OnWorkspace).
//   2. When a relative target exists ONLY in CWD (inside --root) and not in repo worktree,
//      MCP falls back to CWD and propagates the CWD-fallback warning into both
//      skeptics_estimate warnings and skeptics_review Markdown warnings.
//
// Runs serially (no t.Parallel) because it mutates process CWD.
func TestMCP_RepoRelativeCollisionAndCWDFallbackWarning(t *testing.T) {
	base := t.TempDir()
	allowedRoot := filepath.Join(base, "allowed")
	cwdDir := filepath.Join(allowedRoot, "cwd")
	worktree := filepath.Join(allowedRoot, "worktree")
	for _, d := range []string{
		filepath.Join(cwdDir, "docs"),
		filepath.Join(worktree, "docs"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	write := func(p, content string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Distinct sentinels in CWD vs worktree for collision testing.
	write(filepath.Join(cwdDir, "docs", "plan.md"), "# Plan\nSENTINEL_FROM_CWD_TARGET\n")
	write(filepath.Join(worktree, "docs", "plan.md"), "# Plan\nSENTINEL_FROM_WORKTREE_TARGET\n")
	write(filepath.Join(cwdDir, "docs", "rules.md"), "# Rules\nSENTINEL_FROM_CWD_RULE\n")
	write(filepath.Join(worktree, "docs", "rules.md"), "# Rules\nSENTINEL_FROM_WORKTREE_RULE\n")
	// CWD-only target for fallback warning test.
	write(filepath.Join(cwdDir, "docs", "cwd-only.md"), "# CWD Only\nSENTINEL_CWD_ONLY\n")

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(cwdDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	t.Run("cwd_vs_worktree_collision_worktree_wins_in_staging", func(t *testing.T) {
		var mu sync.Mutex
		var stagedTargetBody, stagedRuleBody string

		svc := isolatedService()
		svc.OnWorkspace = func(dir string) {
			var tBody, rBody string
			_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, werr error) error {
				if werr != nil || d.IsDir() {
					return nil
				}
				rel, rerr := filepath.Rel(dir, p)
				if rerr != nil {
					return nil
				}
				relSlash := filepath.ToSlash(rel)
				data, derr := os.ReadFile(p)
				if derr != nil {
					return nil
				}
				switch {
				case strings.HasPrefix(relSlash, "targets/") && strings.HasSuffix(relSlash, "plan.md"):
					tBody = string(data)
				case strings.HasPrefix(relSlash, "rules/") && strings.HasSuffix(relSlash, "rules.md"):
					rBody = string(data)
				}
				return nil
			})
			mu.Lock()
			stagedTargetBody = tBody
			stagedRuleBody = rBody
			mu.Unlock()
		}

		env := startInMemoryTestServer(t, Config{Roots: []string{allowedRoot}, SaveReports: false}, svc)
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"repo":     worktree,
				"targets":  []string{"docs/plan.md"},
				"rules":    []string{"docs/rules.md"},
				"mode":     "car",
				"provider": "mock",
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_estimate failed: err=%v res=%+v", err, res)
		}

		mu.Lock()
		gotTarget := stagedTargetBody
		gotRule := stagedRuleBody
		mu.Unlock()

		if !strings.Contains(gotTarget, "SENTINEL_FROM_WORKTREE_TARGET") || strings.Contains(gotTarget, "SENTINEL_FROM_CWD_TARGET") {
			t.Fatalf("staged target content should come from worktree, got:\n%s", gotTarget)
		}
		if !strings.Contains(gotRule, "SENTINEL_FROM_WORKTREE_RULE") || strings.Contains(gotRule, "SENTINEL_FROM_CWD_RULE") {
			t.Fatalf("staged rule content should come from worktree, got:\n%s", gotRule)
		}
	})

	t.Run("cwd_fallback_propagates_warning_to_estimate_and_review", func(t *testing.T) {
		svc := isolatedService()
		env := startInMemoryTestServer(t, Config{Roots: []string{allowedRoot}, SaveReports: false}, svc)
		ctx := context.Background()

		// 1. skeptics_estimate
		estRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"repo":     worktree,
				"targets":  []string{"docs/cwd-only.md"},
				"mode":     "car",
				"provider": "mock",
			},
		})
		if err != nil || estRes.IsError {
			t.Fatalf("skeptics_estimate(cwd fallback) failed: err=%v res=%+v", err, estRes)
		}
		var est service.EstimateJSON
		if err := json.Unmarshal([]byte(firstText(t, estRes)), &est); err != nil {
			t.Fatalf("unmarshal EstimateJSON: %v", err)
		}
		foundEstWarn := false
		for _, w := range est.Warnings {
			if strings.Contains(w, "fell back to current working directory") && strings.Contains(w, "docs/cwd-only.md") {
				foundEstWarn = true
				break
			}
		}
		if !foundEstWarn {
			t.Fatalf("EstimateJSON.Warnings missing CWD-fallback warning; got: %v", est.Warnings)
		}

		// 2. skeptics_review
		revRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_review",
			Arguments: map[string]any{
				"repo":          worktree,
				"targets":       []string{"docs/cwd-only.md"},
				"mode":          "car",
				"provider":      "mock",
				"max_reviewers": 1,
				"lite":          true,
			},
		})
		if err != nil || revRes.IsError {
			t.Fatalf("skeptics_review(cwd fallback) failed: err=%v res=%+v", err, revRes)
		}
		md := firstText(t, revRes)
		if !strings.Contains(md, "fell back to current working directory") {
			t.Fatalf("skeptics_review Markdown missing CWD-fallback warning:\n%s", md)
		}
	})

	t.Run("no_root_save_reports_resolves_relative_target_to_repo", func(t *testing.T) {
		// Create a target present ONLY in worktree (not in CWD).
		repoOnlyTarget := filepath.Join(worktree, "docs", "repo-only-spec.md")
		if err := os.WriteFile(repoOnlyTarget, []byte("# Spec\nREPO_ONLY_SPEC\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		svc := isolatedService()
		env := startInMemoryTestServer(t, Config{Roots: nil, SaveReports: true}, svc)
		revRes, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_review",
			Arguments: map[string]any{
				"repo":          worktree,
				"targets":       []string{"docs/repo-only-spec.md"},
				"mode":          "car",
				"provider":      "mock",
				"max_reviewers": 1,
				"lite":          true,
			},
		})
		if err != nil || revRes.IsError {
			t.Fatalf("skeptics_review(Roots=nil, SaveReports=true) failed: err=%v res=%+v", err, revRes)
		}

		// Report MUST be saved inside <worktree>/docs/skeptics-reviews/ (NOT under CWD!).
		repoReportsDir := filepath.Join(worktree, "docs", "skeptics-reviews")
		entries, err := os.ReadDir(repoReportsDir)
		if err != nil || len(entries) == 0 {
			t.Fatalf("expected auto-saved report inside %q, err=%v entries=%v", repoReportsDir, err, entries)
		}
		cwdReportsDir := filepath.Join(cwdDir, "docs", "skeptics-reviews")
		if _, err := os.Stat(cwdReportsDir); !os.IsNotExist(err) {
			t.Fatalf("report must NOT be saved in CWD %q, stat err=%v", cwdReportsDir, err)
		}
	})
}

func TestMCPExcludeGlobsForwarding(t *testing.T) {
	wantGlobs := []string{"fixtures/*.json", "*.snap.json"}

	var gotReviewGlobs, gotEstimateGlobs, gotStartEstimateGlobs, gotStartReviewGlobs []string
	reviewDone := make(chan struct{}, 2)

	fb := &fakeBackend{
		reviewFn: func(_ context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			gotReviewGlobs = append([]string(nil), req.ExcludeGlobs...)
			gotStartReviewGlobs = append([]string(nil), req.ExcludeGlobs...)
			reviewDone <- struct{}{}
			return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeCAR, Provider: "mock"}}, nil
		},
		estimateFn: func(_ context.Context, req service.EstimateRequest, _ io.Writer) (service.EstimateJSON, error) {
			gotEstimateGlobs = append([]string(nil), req.ExcludeGlobs...)
			gotStartEstimateGlobs = append([]string(nil), req.ExcludeGlobs...)
			return service.EstimateJSON{Mode: "car", Provider: "mock"}, nil
		},
	}

	env := startInMemoryTestServer(t, Config{}, fb)
	ctx := context.Background()

	t.Run("schema_exposes_exclude_globs", func(t *testing.T) {
		listRes, err := env.clientSession.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("ListTools failed: %v", err)
		}
		for _, tool := range listRes.Tools {
			if tool.Name == "skeptics_review" || tool.Name == "skeptics_start_review" || tool.Name == "skeptics_estimate" {
				schemaMap := tool.InputSchema.(map[string]any)
				props := schemaMap["properties"].(map[string]any)
				if _, ok := props["exclude_globs"]; !ok {
					t.Fatalf("%s schema missing exclude_globs property", tool.Name)
				}
			}
		}
	})

	t.Run("skeptics_estimate_forwards_exclude_globs", func(t *testing.T) {
		gotEstimateGlobs = nil
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"mode":          "car",
				"exclude_globs": wantGlobs,
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_estimate failed: err=%v res=%+v", err, res)
		}
		if !reflect.DeepEqual(gotEstimateGlobs, wantGlobs) {
			t.Fatalf("EstimateRequest.ExcludeGlobs = %#v, want %#v", gotEstimateGlobs, wantGlobs)
		}
	})

	t.Run("skeptics_review_forwards_exclude_globs", func(t *testing.T) {
		gotReviewGlobs = nil
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_review",
			Arguments: map[string]any{
				"mode":          "car",
				"exclude_globs": wantGlobs,
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_review failed: err=%v res=%+v", err, res)
		}
		<-reviewDone
		if !reflect.DeepEqual(gotReviewGlobs, wantGlobs) {
			t.Fatalf("ReviewRequest.ExcludeGlobs = %#v, want %#v", gotReviewGlobs, wantGlobs)
		}
	})

	t.Run("skeptics_start_review_forwards_exclude_globs_to_preflight_estimate_and_async_review", func(t *testing.T) {
		gotStartEstimateGlobs = nil
		gotStartReviewGlobs = nil
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name: "skeptics_start_review",
			Arguments: map[string]any{
				"mode":          "car",
				"exclude_globs": wantGlobs,
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_start_review failed: err=%v res=%+v", err, res)
		}
		select {
		case <-reviewDone:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for async review to run")
		}
		if !reflect.DeepEqual(gotStartEstimateGlobs, wantGlobs) {
			t.Fatalf("start_review preflight EstimateRequest.ExcludeGlobs = %#v, want %#v", gotStartEstimateGlobs, wantGlobs)
		}
		if !reflect.DeepEqual(gotStartReviewGlobs, wantGlobs) {
			t.Fatalf("start_review async ReviewRequest.ExcludeGlobs = %#v, want %#v", gotStartReviewGlobs, wantGlobs)
		}
	})
}

func makeLargeReviewResult(numFindings int) review.Result {
	findings := make([]review.AdjudicatedItem, numFindings)
	for i := range findings {
		findings[i] = review.AdjudicatedItem{
			Title:                 fmt.Sprintf("Finding %03d: subtle edge case", i+1),
			Finding:               fmt.Sprintf("Detailed finding %03d: %s", i+1, strings.Repeat("verbose finding explanation ", 20)),
			Location:              fmt.Sprintf("internal/pkg/file_%02d.go:%d", i%10, i+1),
			Severity:              review.SeverityHigh,
			Category:              "correctness",
			Evidence:              strings.Repeat("concrete evidence line ", 15),
			FailureScenario:       strings.Repeat("failure scenario details ", 12),
			Impact:                "Production outage or data corruption",
			Recommendation:        strings.Repeat("remediation step ", 12),
			Confidence:            review.ConfidenceHigh,
			EvidenceBasis:         review.EvidenceBasisVerifiedSource,
			SourceFindingIDs:      []string{fmt.Sprintf("F-%03d", i+1)},
			AdjudicationRationale: "Corroborated across reviewers",
		}
	}
	return review.Result{
		Mode:          evidence.ModeCAR,
		TargetSummary: "docs/spec.md",
		Provider:      "mock",
		Model:         "mock-v1",
		Charters:      []string{"intent-requirements", "hostile-generalist"},
		Duration:      3 * time.Second,
		Findings:      findings,
		CoverageAudit: review.CoverageAudit{
			OverallAssessment: "Thorough coverage across active charters.",
			CharterCoverage: []review.CharterCoverage{
				{CharterID: "intent-requirements", Status: review.CoverageCovered, Notes: "All requirements checked"},
				{CharterID: "hostile-generalist", Status: review.CoverageCovered, Notes: "Failure modes audited"},
			},
		},
	}
}

func extractSavedReportPath(t *testing.T, text string) string {
	t.Helper()
	firstLine, _, _ := strings.Cut(text, "\n")
	start := strings.IndexByte(firstLine, '`')
	if start < 0 {
		t.Fatalf("expected backtick-quoted saved report path in banner line %q", firstLine)
	}
	end := strings.IndexByte(firstLine[start+1:], '`')
	if end < 0 {
		t.Fatalf("expected closing backtick in banner line %q", firstLine)
	}
	return firstLine[start+1 : start+1+end]
}

func TestMCPLeanInlineReport(t *testing.T) {
	largeRes := makeLargeReviewResult(30)
	fullLargeMD := report.RenderMarkdown(largeRes)
	if len(fullLargeMD) <= MaxInlineMCPReportBytes {
		t.Fatalf("test fixture must exceed MaxInlineMCPReportBytes (%d), got %d bytes", MaxInlineMCPReportBytes, len(fullLargeMD))
	}

	smallRes := makeLargeReviewResult(1)
	fullSmallMD := report.RenderMarkdown(smallRes)
	if len(fullSmallMD) >= MaxInlineMCPReportBytes-512 {
		t.Fatalf("small test fixture must be well under MaxInlineMCPReportBytes (%d), got %d bytes", MaxInlineMCPReportBytes, len(fullSmallMD))
	}

	t.Run("save_reports_true_over_24KiB_returns_lean_summary_and_saves_full_md", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		fb := &fakeBackend{
			reviewFn: func(context.Context, service.ReviewRequest, io.Writer) (service.ReviewOutput, error) {
				return service.ReviewOutput{Result: largeRes}, nil
			},
		}
		env := startInMemoryTestServer(t, Config{Roots: []string{dir}, SaveReports: true}, fb)
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"targets": []string{target}, "mode": "bar"},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_review failed: err=%v res=%+v", err, res)
		}
		got := firstText(t, res)
		if len(got) > MaxInlineMCPReportBytes {
			t.Fatalf("inline MCP text len = %d, exceeds MaxInlineMCPReportBytes (%d)", len(got), MaxInlineMCPReportBytes)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("inline MCP text contains invalid UTF-8")
		}

		savedPath := extractSavedReportPath(t, got)
		diskBytes, err := os.ReadFile(savedPath)
		if err != nil {
			t.Fatalf("failed to read saved report at %q: %v", savedPath, err)
		}
		if string(diskBytes) != fullLargeMD {
			t.Fatalf("on-disk saved report (%d bytes) does not match full pure Markdown (%d bytes)", len(diskBytes), len(fullLargeMD))
		}
		for _, want := range []string{
			savedPath,
			"## Run Metadata",
			"## Panel Snapshot",
			"## Triage Summary",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("expected lean inline MCP response to contain %q", want)
			}
		}
		if strings.Contains(got, "## Findings (Actionable)") {
			t.Errorf("expected lean inline MCP response to omit verbose Findings section")
		}
	})

	t.Run("save_reports_true_under_24KiB_returns_full_markdown_unchanged", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		fb := &fakeBackend{
			reviewFn: func(context.Context, service.ReviewRequest, io.Writer) (service.ReviewOutput, error) {
				return service.ReviewOutput{Result: smallRes}, nil
			},
		}
		env := startInMemoryTestServer(t, Config{Roots: []string{dir}, SaveReports: true}, fb)
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"targets": []string{target}, "mode": "bar"},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_review failed: err=%v res=%+v", err, res)
		}
		got := firstText(t, res)
		savedPath := extractSavedReportPath(t, got)
		want := fmt.Sprintf("> Saved report: `%s`\n\n%s", savedPath, fullSmallMD)
		if got != want {
			t.Fatalf("expected full Markdown unchanged for <= 24 KiB report:\n got len=%d\nwant len=%d", len(got), len(want))
		}
		diskBytes, err := os.ReadFile(savedPath)
		if err != nil {
			t.Fatalf("failed to read saved report at %q: %v", savedPath, err)
		}
		if string(diskBytes) != fullSmallMD {
			t.Fatalf("on-disk saved report mismatch")
		}
	})

	t.Run("save_reports_false_over_24KiB_returns_full_markdown_unchanged", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		fb := &fakeBackend{
			reviewFn: func(context.Context, service.ReviewRequest, io.Writer) (service.ReviewOutput, error) {
				return service.ReviewOutput{Result: largeRes}, nil
			},
		}
		env := startInMemoryTestServer(t, Config{Roots: []string{dir}, SaveReports: false}, fb)
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"targets": []string{target}, "mode": "bar"},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_review failed: err=%v res=%+v", err, res)
		}
		got := firstText(t, res)
		if got != fullLargeMD {
			t.Fatalf("expected full Markdown unchanged when SaveReports=false (got %d bytes, want %d bytes)", len(got), len(fullLargeMD))
		}
	})

	t.Run("save_reports_true_save_failure_returns_full_markdown_unchanged", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Place a regular file where the skeptics-reviews/ directory would be created
		// so saveReviewReport fails deterministically on both Windows and Unix.
		if err := os.WriteFile(filepath.Join(dir, reviewReportsSubdir), []byte("blocker"), 0o644); err != nil {
			t.Fatal(err)
		}

		fb := &fakeBackend{
			reviewFn: func(context.Context, service.ReviewRequest, io.Writer) (service.ReviewOutput, error) {
				return service.ReviewOutput{Result: largeRes}, nil
			},
		}
		var stderrBuf bytes.Buffer
		srv, err := NewServer(Config{Roots: []string{dir}, SaveReports: true}, fb, &stderrBuf)
		if err != nil {
			t.Fatalf("NewServer failed: %v", err)
		}
		serverTransport, clientTransport := mcp.NewInMemoryTransports()
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() { errCh <- srv.Run(ctx, serverTransport) }()
		client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
		cs, err := client.Connect(ctx, clientTransport, nil)
		if err != nil {
			cancel()
			t.Fatalf("client.Connect failed: %v", err)
		}
		t.Cleanup(func() {
			_ = cs.Close()
			cancel()
			<-errCh
		})

		res, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"targets": []string{target}, "mode": "bar"},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_review failed: err=%v res=%+v", err, res)
		}
		got := firstText(t, res)
		if got != fullLargeMD {
			t.Fatalf("expected full Markdown unchanged on saveReviewReport failure (got %d bytes, want %d bytes)", len(got), len(fullLargeMD))
		}
		if !strings.Contains(stderrBuf.String(), "warning: failed to auto-save review report") {
			t.Errorf("expected auto-save warning on stderr, got: %q", stderrBuf.String())
		}
	})
}
