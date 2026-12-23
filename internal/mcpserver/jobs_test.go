package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pruuk/council_of_skeptics/internal/evidence"
	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/report"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

func mustStartAsyncReview(t *testing.T, cs *mcp.ClientSession, args map[string]any) startReviewResponse {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "skeptics_start_review",
		Arguments: args,
	})
	if err != nil {
		t.Fatalf("skeptics_start_review protocol error: %v", err)
	}
	if res.IsError {
		t.Fatalf("skeptics_start_review tool error: %s", firstText(t, res))
	}
	var out startReviewResponse
	if err := json.Unmarshal([]byte(firstText(t, res)), &out); err != nil {
		t.Fatalf("unmarshal startReviewResponse: %v", err)
	}
	if !strings.HasPrefix(out.JobID, "rev_") {
		t.Fatalf("expected job_id prefixed with rev_, got %q", out.JobID)
	}
	if out.Status != "running" {
		t.Fatalf("expected status running, got %q", out.Status)
	}
	return out
}

func TestAsyncReviewLifecycleAndIncludeJSON(t *testing.T) {
	stage2Reached := make(chan struct{})
	release := make(chan struct{})

	fb := &fakeBackend{
		reviewFn: func(ctx context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			if req.OnProgress != nil {
				req.OnProgress(review.ProgressEvent{Stage: "stage1", Message: "Staged evidence"})
				req.OnProgress(review.ProgressEvent{Stage: "stage2", Message: "Running reviewers"})
				req.OnProgress(review.ProgressEvent{Stage: "", Message: "ignored empty stage"})
			}
			close(stage2Reached)
			select {
			case <-release:
			case <-ctx.Done():
				return service.ReviewOutput{}, ctx.Err()
			}
			if req.OnProgress != nil {
				req.OnProgress(review.ProgressEvent{Stage: "stage4", Message: "Adjudicating"})
			}
			return service.ReviewOutput{
				Result: review.Result{
					Mode:     evidence.ModeBAR,
					Provider: "mock",
				},
			}, nil
		},
	}

	env := startInMemoryTestServer(t, Config{}, fb)
	ctx := context.Background()

	started := mustStartAsyncReview(t, env.clientSession, map[string]any{
		"mode":         "bar",
		"include_json": true,
	})

	select {
	case <-stage2Reached:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("backend did not reach stage2")
	}

	// Poll with wait_seconds: 0 -> running + live stage from OnProgress.
	getRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "skeptics_get_review",
		Arguments: map[string]any{
			"job_id":       started.JobID,
			"wait_seconds": 0,
		},
	})
	if err != nil || getRes.IsError {
		close(release)
		t.Fatalf("get(wait_seconds=0) failed: err=%v res=%+v", err, getRes)
	}
	var status getReviewStatusResponse
	if err := json.Unmarshal([]byte(firstText(t, getRes)), &status); err != nil {
		close(release)
		t.Fatalf("unmarshal getReviewStatusResponse: %v", err)
	}
	if status.Status != "running" || status.Stage != "stage2" || status.Message != "Running reviewers" {
		close(release)
		t.Fatalf("unexpected running status: %+v", status)
	}
	if status.ElapsedMS < 0 {
		close(release)
		t.Fatalf("expected non-negative elapsed_ms, got %d", status.ElapsedMS)
	}

	// Release backend and long-poll with wait_seconds: 5 -> Markdown + JSON.
	close(release)
	finalRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "skeptics_get_review",
		Arguments: map[string]any{
			"job_id":       started.JobID,
			"wait_seconds": 5,
		},
	})
	if err != nil || finalRes.IsError {
		t.Fatalf("get(wait_seconds=5) failed: err=%v res=%+v", err, finalRes)
	}
	if len(finalRes.Content) != 2 {
		t.Fatalf("expected 2 content blocks (Markdown + JSON), got %d", len(finalRes.Content))
	}
	if !strings.Contains(firstText(t, finalRes), "# Skeptics' Council Review Report") {
		t.Fatalf("expected Markdown header, got: %s", firstText(t, finalRes))
	}
	jsonBlock, ok := finalRes.Content[1].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected 2nd block *mcp.TextContent, got %T", finalRes.Content[1])
	}
	var parsed report.JSONReport
	if err := json.Unmarshal([]byte(jsonBlock.Text), &parsed); err != nil {
		t.Fatalf("unmarshal JSON report: %v", err)
	}
	if parsed.SchemaVersion != report.SchemaVersion {
		t.Fatalf("schema_version = %d, want %d", parsed.SchemaVersion, report.SchemaVersion)
	}
}

func TestAsyncGetReviewLongPollTimeoutAndCallerCancel(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var jobCtxCanceled atomic.Bool

	fb := &fakeBackend{
		reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			close(entered)
			select {
			case <-release:
				return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
			case <-ctx.Done():
				jobCtxCanceled.Store(true)
				return service.ReviewOutput{}, ctx.Err()
			}
		},
	}

	env := startInMemoryTestServer(t, Config{}, fb)
	started := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("backend did not start")
	}

	// 1. wait_seconds: 1 returns "running" without canceling the background job.
	res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "skeptics_get_review",
		Arguments: map[string]any{
			"job_id":       started.JobID,
			"wait_seconds": 1,
		},
	})
	if err != nil || res.IsError {
		close(release)
		t.Fatalf("get(wait_seconds=1) failed: err=%v res=%+v", err, res)
	}
	var st getReviewStatusResponse
	if err := json.Unmarshal([]byte(firstText(t, res)), &st); err != nil {
		close(release)
		t.Fatal(err)
	}
	if st.Status != "running" {
		close(release)
		t.Fatalf("expected status running after 1s timeout, got %+v", st)
	}

	// 2. Canceling get's callCtx returns [canceled] WITHOUT canceling jobCtx.
	pollCtx, cancelPoll := context.WithCancel(context.Background())
	waitSec := 30
	pollDone := make(chan *mcp.CallToolResult, 1)
	go func() {
		r, _, _ := env.srv.handleGetReview(pollCtx, nil, getReviewInput{
			JobID:       started.JobID,
			WaitSeconds: &waitSec,
		})
		pollDone <- r
	}()
	time.Sleep(50 * time.Millisecond)
	cancelPoll()

	select {
	case r := <-pollDone:
		if r == nil || !r.IsError || !strings.HasPrefix(firstText(t, r), "[canceled]") {
			close(release)
			t.Fatalf("expected [canceled] on poll callCtx cancel, got: %+v", r)
		}
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("handleGetReview did not unblock on callCtx cancel")
	}

	if jobCtxCanceled.Load() {
		close(release)
		t.Fatal("canceling get_review callCtx must NOT cancel background jobCtx")
	}

	// Background job still completes cleanly.
	close(release)
	finalRes, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "skeptics_get_review",
		Arguments: map[string]any{
			"job_id":       started.JobID,
			"wait_seconds": 5,
		},
	})
	if err != nil || finalRes.IsError {
		t.Fatalf("expected background job to complete after poll cancel: err=%v res=%+v", err, finalRes)
	}
	if !strings.Contains(firstText(t, finalRes), "# Skeptics' Council Review Report") {
		t.Fatalf("expected Markdown report, got: %s", firstText(t, finalRes))
	}
}

func TestAsyncCancelReviewAndImmediateSemReuse(t *testing.T) {
	t.Run("cancel_releases_sem_before_done_and_idempotent", func(t *testing.T) {
		entered := make(chan struct{}, 2)
		var callNum atomic.Int32
		fb := &fakeBackend{
			reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				n := callNum.Add(1)
				entered <- struct{}{}
				if n == 1 {
					<-ctx.Done()
					// Simulate backend returning a wrapped provider error on kill;
					// finishJob must still normalize to [canceled].
					return service.ReviewOutput{}, fmt.Errorf("subprocess killed: %w", provider.ErrUnavailable)
				}
				return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
			},
		}

		env := startInMemoryTestServer(t, Config{MaxConcurrentReviews: 1}, fb)
		ctx := context.Background()

		job1 := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("job1 did not start")
		}

		cancelRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_cancel_review",
			Arguments: map[string]any{"job_id": job1.JobID},
		})
		if err != nil || cancelRes.IsError {
			t.Fatalf("cancel failed: err=%v res=%+v", err, cancelRes)
		}
		var cResp cancelReviewResponse
		if err := json.Unmarshal([]byte(firstText(t, cancelRes)), &cResp); err != nil {
			t.Fatal(err)
		}
		if cResp.Status != "canceled" {
			t.Fatalf("expected canceled, got %+v", cResp)
		}

		// Immediate start under MaxConcurrentReviews: 1 MUST succeed because reviewSem
		// is released strictly BEFORE job.done closes.
		job2 := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
		res2, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": job2.JobID, "wait_seconds": 5},
		})
		if err != nil || res2.IsError {
			t.Fatalf("job2 failed: err=%v res=%+v", err, res2)
		}

		// get on canceled job1 must return [canceled] (even though backend returned ErrUnavailable).
		getCanceled, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": job1.JobID, "wait_seconds": 0},
		})
		if err != nil {
			t.Fatalf("unexpected protocol error: %v", err)
		}
		if !getCanceled.IsError || !strings.HasPrefix(firstText(t, getCanceled), "[canceled]") {
			t.Fatalf("expected [canceled] for canceled job1, got: %s", firstText(t, getCanceled))
		}

		// Second cancel on already-canceled job is idempotent JSON.
		cancelAgain, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_cancel_review",
			Arguments: map[string]any{"job_id": job1.JobID},
		})
		if err != nil || cancelAgain.IsError {
			t.Fatalf("idempotent cancel failed: err=%v res=%+v", err, cancelAgain)
		}
		var cResp2 cancelReviewResponse
		if err := json.Unmarshal([]byte(firstText(t, cancelAgain)), &cResp2); err != nil {
			t.Fatal(err)
		}
		if cResp2.Status != "canceled" {
			t.Fatalf("expected idempotent status canceled, got %+v", cResp2)
		}
	})

	t.Run("cancel_timeout_canceling_and_nil_return_normalization_and_callctx_cancel", func(t *testing.T) {
		entered := make(chan struct{})
		allowFinish := make(chan struct{})

		fb := &fakeBackend{
			reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				close(entered)
				<-ctx.Done()
				<-allowFinish
				// Even if backend returns nil error after cancel, finishJob must normalize to [canceled].
				return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
			},
		}

		env := startInMemoryTestServer(t, Config{}, fb)
		env.srv.jobs.mu.Lock()
		env.srv.jobs.cancelWaitTimeout = 60 * time.Millisecond
		env.srv.jobs.mu.Unlock()

		ctx := context.Background()
		job := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(allowFinish)
			t.Fatal("job did not start")
		}

		// First cancel hits cancelWaitTimeout -> returns status "canceling".
		res1, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_cancel_review",
			Arguments: map[string]any{"job_id": job.JobID},
		})
		if err != nil || res1.IsError {
			close(allowFinish)
			t.Fatalf("cancel1 failed: err=%v res=%+v", err, res1)
		}
		var c1 cancelReviewResponse
		if err := json.Unmarshal([]byte(firstText(t, res1)), &c1); err != nil {
			close(allowFinish)
			t.Fatal(err)
		}
		if c1.Status != "canceling" {
			close(allowFinish)
			t.Fatalf("expected canceling on timeout, got %+v", c1)
		}

		// Second cancel while "canceling" waits without duplicate cancel and returns "canceling" on timeout.
		res2, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_cancel_review",
			Arguments: map[string]any{"job_id": job.JobID},
		})
		if err != nil || res2.IsError {
			close(allowFinish)
			t.Fatalf("cancel2 failed: err=%v res=%+v", err, res2)
		}
		var c2 cancelReviewResponse
		if err := json.Unmarshal([]byte(firstText(t, res2)), &c2); err != nil {
			close(allowFinish)
			t.Fatal(err)
		}
		if c2.Status != "canceling" {
			close(allowFinish)
			t.Fatalf("expected canceling on second cancel, got %+v", c2)
		}

		// callCtx cancellation during cancel returns [canceled].
		env.srv.jobs.mu.Lock()
		env.srv.jobs.cancelWaitTimeout = 5 * time.Second
		env.srv.jobs.mu.Unlock()
		cCtx, cancelCall := context.WithCancel(context.Background())
		cancelDone := make(chan *mcp.CallToolResult, 1)
		go func() {
			r, _, _ := env.srv.handleCancelReview(cCtx, nil, cancelReviewInput{JobID: job.JobID})
			cancelDone <- r
		}()
		time.Sleep(40 * time.Millisecond)
		cancelCall()
		select {
		case r := <-cancelDone:
			if r == nil || !r.IsError || !strings.HasPrefix(firstText(t, r), "[canceled]") {
				close(allowFinish)
				t.Fatalf("expected [canceled] on cancel callCtx cancel, got: %+v", r)
			}
		case <-time.After(3 * time.Second):
			close(allowFinish)
			t.Fatal("handleCancelReview did not unblock on callCtx cancel")
		}

		// Release backend (returns nil error); get must still report [canceled].
		close(allowFinish)
		finalRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": job.JobID, "wait_seconds": 5},
		})
		if err != nil {
			t.Fatalf("unexpected protocol error: %v", err)
		}
		if !finalRes.IsError || !strings.HasPrefix(firstText(t, finalRes), "[canceled]") {
			t.Fatalf("expected [canceled] when backend returned nil during cancel, got: %s", firstText(t, finalRes))
		}
	})
}

func TestAsyncCleanEOFShutdownCancelsRunningJobs(t *testing.T) {
	entered := make(chan struct{})
	jobCanceled := make(chan struct{})
	allowCleanupFinish := make(chan struct{})
	var cleanupFinished atomic.Bool

	fb := &fakeBackend{
		reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			close(entered)
			<-ctx.Done()
			close(jobCanceled)
			<-allowCleanupFinish
			cleanupFinished.Store(true)
			return service.ReviewOutput{}, ctx.Err()
		},
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- Serve(context.Background(), Config{}, fb, c2sR, s2cW, io.Discard)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "eof-client", Version: "1.0.0"}, nil)
	clientTransport := &mcp.IOTransport{
		Reader: s2cR,
		Writer: c2sW,
	}
	cs, err := client.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		_ = c2sW.Close()
		_ = s2cR.Close()
		close(allowCleanupFinish)
		t.Fatalf("client.Connect failed: %v", err)
	}

	_ = mustStartAsyncReview(t, cs, map[string]any{"mode": "bar"})

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		_ = cs.Close()
		close(allowCleanupFinish)
		t.Fatal("async job did not start")
	}

	// Trigger clean client EOF by closing client session / pipe.
	_ = cs.Close()
	_ = c2sW.Close()

	// Running async job's jobCtx MUST be canceled on clean EOF.
	select {
	case <-jobCanceled:
	case <-time.After(3 * time.Second):
		close(allowCleanupFinish)
		t.Fatal("clean EOF shutdown did not cancel running async job")
	}

	// Serve MUST wait for cleanup barrier before returning.
	select {
	case err := <-serveDone:
		close(allowCleanupFinish)
		t.Fatalf("Serve returned before async cleanup barrier finished (cleanupFinished=%v, err=%v)", cleanupFinished.Load(), err)
	case <-time.After(150 * time.Millisecond):
	}

	// Release cleanup barrier; Serve must return nil (clean EOF, NOT context.Canceled).
	close(allowCleanupFinish)
	select {
	case err := <-serveDone:
		if !cleanupFinished.Load() {
			t.Fatal("cleanupFinished is false after Serve returned")
		}
		if err != nil {
			t.Fatalf("expected nil from Serve on clean EOF, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return after cleanup barrier released")
	}
}

func TestAsyncSharedReviewSemAndSafetyCap(t *testing.T) {
	t.Run("shared_reviewSem_blocks_both_start_and_sync_review", func(t *testing.T) {
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		fb := &fakeBackend{
			reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				select {
				case entered <- struct{}{}:
				default:
				}
				select {
				case <-release:
					return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
				case <-ctx.Done():
					return service.ReviewOutput{}, ctx.Err()
				}
			},
		}

		env := startInMemoryTestServer(t, Config{MaxConcurrentReviews: 1}, fb)
		ctx := context.Background()

		job := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("async job did not enter backend")
		}

		// Second async start fails fast with [busy].
		resStart, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_start_review",
			Arguments: map[string]any{"mode": "bar"},
		})
		if err != nil || !resStart.IsError || !strings.HasPrefix(firstText(t, resStart), "[busy]") {
			close(release)
			t.Fatalf("expected [busy] for second skeptics_start_review, got err=%v res=%+v", err, resStart)
		}

		// Sync skeptics_review also fails fast with [busy].
		resSync, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"mode": "bar"},
		})
		if err != nil || !resSync.IsError || !strings.HasPrefix(firstText(t, resSync), "[busy]") {
			close(release)
			t.Fatalf("expected [busy] for skeptics_review while async job runs, got err=%v res=%+v", err, resSync)
		}

		close(release)
		_, _ = env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": job.JobID, "wait_seconds": 5},
		})
	})

	t.Run("safety_cap_16_under_unlimited_concurrency", func(t *testing.T) {
		release := make(chan struct{})
		fb := &fakeBackend{
			reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				select {
				case <-release:
					return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
				case <-ctx.Done():
					return service.ReviewOutput{}, ctx.Err()
				}
			},
		}

		env := startInMemoryTestServer(t, Config{MaxConcurrentReviews: 0}, fb)
		ctx := context.Background()

		for i := 0; i < maxActiveAsyncJobs; i++ {
			_ = mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
		}

		// 17th concurrent async job must fail fast with [busy].
		res17, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_start_review",
			Arguments: map[string]any{"mode": "bar"},
		})
		if err != nil || !res17.IsError || !strings.HasPrefix(firstText(t, res17), "[busy]") {
			close(release)
			t.Fatalf("expected [busy] on 17th concurrent async job, got err=%v res=%+v", err, res17)
		}

		close(release)
	})
}

func TestAsyncRetentionEvictionByFinishSeqAndTTL(t *testing.T) {
	t.Run("evicts_oldest_finished_never_running_or_canceling", func(t *testing.T) {
		blockLong := make(chan struct{})
		blockRunning := make(chan struct{})
		blockCanceling := make(chan struct{})
		cancelingEntered := make(chan struct{})

		fb := &fakeBackend{
			reviewFn: func(ctx context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				switch req.Task {
				case "long":
					<-blockLong
				case "running":
					<-blockRunning
				case "canceling":
					close(cancelingEntered)
					<-ctx.Done()
					<-blockCanceling
					return service.ReviewOutput{}, ctx.Err()
				}
				return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
			},
		}

		env := startInMemoryTestServer(t, Config{}, fb)
		env.srv.jobs.mu.Lock()
		env.srv.jobs.cancelWaitTimeout = 20 * time.Millisecond
		env.srv.jobs.mu.Unlock()
		ctx := context.Background()

		// Start long-running job first (will finish 33rd).
		longJob := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar", "task": "long"})
		// Start a running job and a canceling job that stay active throughout.
		runningJob := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar", "task": "running"})
		cancelingJob := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar", "task": "canceling"})
		<-cancelingEntered

		// Put cancelingJob into "canceling" state.
		cancelRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_cancel_review",
			Arguments: map[string]any{"job_id": cancelingJob.JobID},
		})
		if err != nil || cancelRes.IsError {
			close(blockLong)
			close(blockRunning)
			close(blockCanceling)
			t.Fatalf("cancel failed: err=%v res=%+v", err, cancelRes)
		}

		// Run 32 quick jobs to completion.
		quickIDs := make([]string, 0, maxFinishedJobs)
		for i := 0; i < maxFinishedJobs; i++ {
			q := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar", "task": "quick"})
			r, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
				Name:      "skeptics_get_review",
				Arguments: map[string]any{"job_id": q.JobID, "wait_seconds": 5},
			})
			if err != nil || r.IsError {
				close(blockLong)
				close(blockRunning)
				close(blockCanceling)
				t.Fatalf("quick job %d failed: err=%v res=%+v", i, err, r)
			}
			quickIDs = append(quickIDs, q.JobID)
		}

		// Now let longJob finish 33rd -> quickIDs[0] must be evicted, while longJob,
		// runningJob, and cancelingJob must all still exist!
		close(blockLong)
		longRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": longJob.JobID, "wait_seconds": 5},
		})
		if err != nil || longRes.IsError {
			close(blockRunning)
			close(blockCanceling)
			t.Fatalf("longJob should NOT be evicted: err=%v res=%+v", err, longRes)
		}

		// quickIDs[0] (oldest finished) must be evicted.
		evictedRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": quickIDs[0], "wait_seconds": 0},
		})
		if err != nil || !evictedRes.IsError || !strings.Contains(firstText(t, evictedRes), "unknown or expired job_id") {
			close(blockRunning)
			close(blockCanceling)
			t.Fatalf("expected quickIDs[0] to be evicted, got err=%v res=%+v", err, evictedRes)
		}

		// runningJob and cancelingJob MUST NOT be evicted!
		for _, activeID := range []string{runningJob.JobID, cancelingJob.JobID} {
			res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
				Name:      "skeptics_get_review",
				Arguments: map[string]any{"job_id": activeID, "wait_seconds": 0},
			})
			if err != nil || res.IsError {
				close(blockRunning)
				close(blockCanceling)
				t.Fatalf("active job %s was unexpectedly evicted: err=%v res=%+v", activeID, err, res)
			}
		}

		close(blockRunning)
		close(blockCanceling)
	})

	t.Run("ttl_1h_expiration", func(t *testing.T) {
		env := startInMemoryTestServer(t, Config{}, &fakeBackend{})
		ctx := context.Background()

		job := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": job.JobID, "wait_seconds": 5},
		})
		if err != nil || res.IsError {
			t.Fatalf("job failed: err=%v res=%+v", err, res)
		}

		// Backdate finishedAt past 1h TTL.
		env.srv.jobs.mu.Lock()
		env.srv.jobs.jobs[job.JobID].finishedAt = time.Now().Add(-finishedJobTTL - time.Minute)
		env.srv.jobs.mu.Unlock()

		expiredRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": job.JobID, "wait_seconds": 0},
		})
		if err != nil || !expiredRes.IsError || !strings.HasPrefix(firstText(t, expiredRes), "[validation]") {
			t.Fatalf("expected [validation] for TTL-expired job, got err=%v res=%+v", err, expiredRes)
		}
	})
}

func TestAsyncPanicRecoveryAndRenderFailure(t *testing.T) {
	var mode atomic.Int32 // 0=panic, 1=provider err, 2=validation err, 3=ok (for renderJSON failure)
	fb := &fakeBackend{
		reviewFn: func(context.Context, service.ReviewRequest, io.Writer) (service.ReviewOutput, error) {
			switch mode.Load() {
			case 0:
				panic("boom in review")
			case 1:
				return service.ReviewOutput{}, fmt.Errorf("429: %w", provider.ErrRateLimited)
			case 2:
				return service.ReviewOutput{}, fmt.Errorf("bad args: %w", secerr.ErrValidation)
			default:
				return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
			}
		},
	}

	env := startInMemoryTestServer(t, Config{}, fb)
	ctx := context.Background()

	// 1. Panic recovery -> [internal] error, server stays alive.
	mode.Store(0)
	jPanic := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
	resPanic, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_get_review",
		Arguments: map[string]any{"job_id": jPanic.JobID, "wait_seconds": 5},
	})
	if err != nil {
		t.Fatalf("server crashed on panic: %v", err)
	}
	if !resPanic.IsError || !strings.HasPrefix(firstText(t, resPanic), "[internal]") {
		t.Fatalf("expected [internal] from panicked job, got: %s", firstText(t, resPanic))
	}

	// 2. Categorized [provider] error.
	mode.Store(1)
	jProv := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
	resProv, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_get_review",
		Arguments: map[string]any{"job_id": jProv.JobID, "wait_seconds": 5},
	})
	if err != nil || !resProv.IsError || !strings.HasPrefix(firstText(t, resProv), "[provider]") {
		t.Fatalf("expected [provider], got err=%v res=%+v", err, resProv)
	}

	// 3. Categorized [validation] error.
	mode.Store(2)
	jVal := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
	resVal, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_get_review",
		Arguments: map[string]any{"job_id": jVal.JobID, "wait_seconds": 5},
	})
	if err != nil || !resVal.IsError || !strings.HasPrefix(firstText(t, resVal), "[validation]") {
		t.Fatalf("expected [validation], got err=%v res=%+v", err, resVal)
	}

	// 4. Injected renderJSON failure -> job marked "failed" (never "completed" with empty JSON).
	mode.Store(3)
	env.srv.jobs.renderJSON = func(review.Result) ([]byte, error) {
		return nil, errors.New("injected json marshal failure")
	}
	jJSON := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar", "include_json": true})
	resJSON, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_get_review",
		Arguments: map[string]any{"job_id": jJSON.JobID, "wait_seconds": 5},
	})
	if err != nil || !resJSON.IsError || !strings.Contains(firstText(t, resJSON), "injected json marshal failure") {
		t.Fatalf("expected [internal] renderJSON failure, got err=%v res=%+v", err, resJSON)
	}
}

func TestAsyncValidationGuards(t *testing.T) {
	env := startInMemoryTestServer(t, Config{}, &fakeBackend{})
	ctx := context.Background()

	// Blank/whitespace/unknown job_id and out-of-range wait_seconds return [validation].
	cases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"get_empty_id", "skeptics_get_review", map[string]any{"job_id": ""}},
		{"get_ws_id", "skeptics_get_review", map[string]any{"job_id": "   "}},
		{"get_unknown_id", "skeptics_get_review", map[string]any{"job_id": "rev_does_not_exist"}},
		{"get_wait_neg", "skeptics_get_review", map[string]any{"job_id": "rev_x", "wait_seconds": -1}},
		{"get_wait_121", "skeptics_get_review", map[string]any{"job_id": "rev_x", "wait_seconds": 121}},
		{"cancel_empty_id", "skeptics_cancel_review", map[string]any{"job_id": ""}},
		{"cancel_ws_id", "skeptics_cancel_review", map[string]any{"job_id": " \t "}},
		{"cancel_unknown_id", "skeptics_cancel_review", map[string]any{"job_id": "rev_missing"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
				Name:      tc.tool,
				Arguments: tc.args,
			})
			if err != nil {
				t.Fatalf("unexpected protocol error: %v", err)
			}
			if !res.IsError || !strings.HasPrefix(firstText(t, res), "[validation]") {
				t.Fatalf("expected [validation], got: %s", firstText(t, res))
			}
		})
	}

	// wait_seconds: 120 is accepted at the upper bound.
	t.Run("get_wait_120_accepted", func(t *testing.T) {
		job := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": job.JobID, "wait_seconds": 120},
		})
		if err != nil || res.IsError {
			t.Fatalf("expected wait_seconds=120 to succeed, got err=%v res=%+v", err, res)
		}
		if !strings.Contains(firstText(t, res), "# Skeptics' Council Review Report") {
			t.Fatalf("expected Markdown report, got: %s", firstText(t, res))
		}
	})

	// Direct NewServer without Server.Run works cleanly without nil-baseCtx panic.
	t.Run("direct_new_server_without_run", func(t *testing.T) {
		srv, err := NewServer(Config{}, &fakeBackend{}, io.Discard)
		if err != nil {
			t.Fatalf("NewServer failed: %v", err)
		}
		res, _, err := srv.handleStartReview(context.Background(), nil, reviewInput{Mode: "bar"})
		if err != nil || res.IsError {
			t.Fatalf("direct handleStartReview failed: err=%v res=%+v", err, res)
		}
		var started startReviewResponse
		if err := json.Unmarshal([]byte(firstText(t, res)), &started); err != nil {
			t.Fatal(err)
		}
		waitSec := 5
		getRes, _, err := srv.handleGetReview(context.Background(), nil, getReviewInput{
			JobID:       started.JobID,
			WaitSeconds: &waitSec,
		})
		if err != nil || getRes.IsError {
			t.Fatalf("direct handleGetReview failed: err=%v res=%+v", err, getRes)
		}
		srv.Wait()
	})
}

func TestAsyncGetReviewWaitSecondsBoundaries(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	fb := &fakeBackend{
		reviewFn: func(ctx context.Context, _ service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			close(entered)
			select {
			case <-release:
				return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
			case <-ctx.Done():
				return service.ReviewOutput{}, ctx.Err()
			}
		},
	}

	env := startInMemoryTestServer(t, Config{}, fb)
	env.srv.jobs.mu.Lock()
	env.srv.jobs.waitUnit = time.Millisecond
	env.srv.jobs.mu.Unlock()
	t.Cleanup(func() { close(release) })

	ctx := context.Background()
	started := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("backend did not start")
	}

	intPtr := func(v int) *int { return &v }
	wantNextAction := "Poll skeptics_get_review again with wait_seconds=45 (Claude Code: stay <= 90 to avoid host auto-backgrounding; Antigravity: up to 120)."

	cases := []struct {
		name        string
		waitSeconds *int
		wantReject  bool
		minElapsed  time.Duration
	}{
		{name: "neg_1_rejected", waitSeconds: intPtr(-1), wantReject: true},
		{name: "over_120_rejected", waitSeconds: intPtr(121), wantReject: true},
		{name: "zero_accepted", waitSeconds: intPtr(0)},
		{name: "claude_max_90_accepted", waitSeconds: intPtr(90)},
		{name: "max_120_accepted", waitSeconds: intPtr(120)},
		{name: "omitted_defaults_to_45", waitSeconds: nil, minElapsed: 25 * time.Millisecond},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"job_id": started.JobID}
			if tc.waitSeconds != nil {
				args["wait_seconds"] = *tc.waitSeconds
			}
			start := time.Now()
			res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
				Name:      "skeptics_get_review",
				Arguments: args,
			})
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("unexpected protocol error: %v", err)
			}
			txt := firstText(t, res)
			if tc.wantReject {
				if !res.IsError || !strings.HasPrefix(txt, "[validation]") {
					t.Fatalf("expected [validation] rejection, got IsError=%v text=%q", res.IsError, txt)
				}
				return
			}
			if res.IsError {
				t.Fatalf("expected accepted wait_seconds, got tool error: %s", txt)
			}
			var st getReviewStatusResponse
			if err := json.Unmarshal([]byte(txt), &st); err != nil {
				t.Fatalf("unmarshal status: %v", err)
			}
			if st.Status != "running" {
				t.Fatalf("status = %q, want running", st.Status)
			}
			if st.NextAction != wantNextAction {
				t.Fatalf("next_action = %q, want %q", st.NextAction, wantNextAction)
			}
			if tc.minElapsed > 0 && elapsed < tc.minElapsed {
				t.Fatalf("omitted wait_seconds returned in %v (< %v); expected default 45 wait units", elapsed, tc.minElapsed)
			}
		})
	}
}

func TestSaveReviewReport(t *testing.T) {
	fixedTime := time.Date(2026, 12, 7, 14, 30, 5, 0, time.Local)
	expectedTS := fixedTime.Local().Format(reportTimestampPattern)

	t.Run("single_file_target_and_collision", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "my plan (v2).md")
		if err := os.WriteFile(file, []byte("# Plan\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		p1, err := saveReviewReportAt("", []string{file}, "", "", "# Report 1\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt #1 failed: %v", err)
		}
		wantDir := filepath.Join(dir, reviewReportsSubdir)
		if filepath.Dir(p1) != wantDir {
			t.Fatalf("saved dir = %q, want %q", filepath.Dir(p1), wantDir)
		}
		if !strings.HasSuffix(filepath.Base(p1), "-"+expectedTS+".md") {
			t.Fatalf("unexpected filename %q", filepath.Base(p1))
		}
		data1, err := os.ReadFile(p1)
		if err != nil || string(data1) != "# Report 1\n" {
			t.Fatalf("unexpected file content: %q, err=%v", string(data1), err)
		}

		// Same-second collision appends -2 via O_EXCL without overwriting #1.
		p2, err := saveReviewReportAt("", []string{file}, "", "", "# Report 2\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt #2 failed: %v", err)
		}
		if !strings.HasSuffix(filepath.Base(p2), "-"+expectedTS+"-2.md") {
			t.Fatalf("expected -2 collision suffix, got %q", filepath.Base(p2))
		}
		data1After, _ := os.ReadFile(p1)
		if string(data1After) != "# Report 1\n" {
			t.Fatalf("first report was overwritten!")
		}
	})

	t.Run("single_dir_target", func(t *testing.T) {
		parent := t.TempDir()
		targetDir := filepath.Join(parent, "mcpserver")
		if err := os.Mkdir(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		p, err := saveReviewReportAt("", []string{targetDir}, "", "", "# Dir Report\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt dir failed: %v", err)
		}
		want := filepath.Join(targetDir, reviewReportsSubdir, "mcpserver-"+expectedTS+".md")
		if p != want {
			t.Fatalf("got %q, want %q", p, want)
		}
	})

	t.Run("diff_only_target", func(t *testing.T) {
		repo := t.TempDir()
		p, err := saveReviewReportAt(repo, nil, "", "", "# Diff Report\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt diff failed: %v", err)
		}
		want := filepath.Join(repo, reviewReportsSubdir, "diff-"+expectedTS+".md")
		if p != want {
			t.Fatalf("got %q, want %q", p, want)
		}
	})

	t.Run("symlinked_subdir_rejected_and_review_still_succeeds", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		target := filepath.Join(dir, "spec.md")
		if err := os.WriteFile(target, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		linkPath := filepath.Join(dir, reviewReportsSubdir)
		makeDirLink(t, outside, linkPath)

		var stderr bytes.Buffer
		srv, err := NewServer(Config{SaveReports: true}, &fakeBackend{}, &stderr)
		if err != nil {
			t.Fatal(err)
		}
		res, _, err := srv.handleReview(context.Background(), nil, reviewInput{
			Targets: []string{target},
			Mode:    "bar",
		})
		if err != nil || res.IsError {
			t.Fatalf("review should still succeed when auto-save fails: err=%v res=%+v", err, res)
		}
		md := firstText(t, res)
		if !strings.Contains(md, "# Skeptics' Council Review Report") {
			t.Fatalf("expected Markdown report, got: %s", md)
		}
		if strings.Contains(md, "> Saved report:") {
			t.Fatalf("should not prepend Saved report banner when save failed: %s", md)
		}
		if !strings.Contains(stderr.String(), "warning: failed to auto-save review report") {
			t.Fatalf("expected warning on stderr, got: %q", stderr.String())
		}
		// Verify nothing was written into outside directory!
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("symlink escape wrote %d files into outside dir!", len(entries))
		}
	})

	t.Run("sync_and_async_save_reports_toggle", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "plan.md")
		if err := os.WriteFile(target, []byte("# Plan\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// SaveReports: false writes nothing.
		envOff := startInMemoryTestServer(t, Config{SaveReports: false}, &fakeBackend{})
		resOff, err := envOff.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_review",
			Arguments: map[string]any{"targets": []string{target}, "mode": "bar"},
		})
		if err != nil || resOff.IsError {
			t.Fatalf("SaveReports=false review failed: err=%v res=%+v", err, resOff)
		}
		if _, err := os.Stat(filepath.Join(dir, reviewReportsSubdir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no skeptics-reviews dir when SaveReports=false, stat err=%v", err)
		}

		// SaveReports: true saves on async review and prepends Saved report line while on-disk file is pure Markdown.
		envOn := startInMemoryTestServer(t, Config{SaveReports: true}, &fakeBackend{})
		job := mustStartAsyncReview(t, envOn.clientSession, map[string]any{"targets": []string{target}, "mode": "bar"})
		resOn, err := envOn.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": job.JobID, "wait_seconds": 5},
		})
		if err != nil || resOn.IsError {
			t.Fatalf("SaveReports=true async review failed: err=%v res=%+v", err, resOn)
		}
		returnedMD := firstText(t, resOn)
		if !strings.HasPrefix(returnedMD, "> Saved report: `") {
			t.Fatalf("expected Saved report banner in returned Markdown, got: %s", returnedMD)
		}
		entries, err := os.ReadDir(filepath.Join(dir, reviewReportsSubdir))
		if err != nil || len(entries) != 1 {
			t.Fatalf("expected 1 saved report file, got %d (err=%v)", len(entries), err)
		}
		diskContent, err := os.ReadFile(filepath.Join(dir, reviewReportsSubdir, entries[0].Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(string(diskContent), "> Saved report:") {
			t.Fatal("on-disk report file must be pure rendered Markdown without Saved report banner")
		}
		if !strings.Contains(string(diskContent), "# Skeptics' Council Review Report") {
			t.Fatalf("unexpected on-disk content: %s", string(diskContent))
		}
	})

	t.Run("multi_target_files", func(t *testing.T) {
		dir := t.TempDir()
		f1 := filepath.Join(dir, "my-plan.md")
		f2 := filepath.Join(dir, "my-spec.md")
		if err := os.WriteFile(f1, []byte("# Plan\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f2, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := saveReviewReportAt("", []string{f1, f2}, "", "", "# Multi Report\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt multi files failed: %v", err)
		}
		want := filepath.Join(dir, reviewReportsSubdir, "my-plan-plus-1-"+expectedTS+".md")
		if p != want {
			t.Fatalf("got %q, want %q", p, want)
		}
	})

	t.Run("multi_target_dir_first", func(t *testing.T) {
		parent := t.TempDir()
		targetDir := filepath.Join(parent, "mcpserver")
		if err := os.Mkdir(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f2 := filepath.Join(parent, "extra1.md")
		f3 := filepath.Join(parent, "extra2.md")
		p, err := saveReviewReportAt("", []string{targetDir, f2, f3}, "", "", "# Multi Dir Report\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt multi dir failed: %v", err)
		}
		want := filepath.Join(targetDir, reviewReportsSubdir, "mcpserver-plus-2-"+expectedTS+".md")
		if p != want {
			t.Fatalf("got %q, want %q", p, want)
		}
	})

	t.Run("multi_target_long_stem_truncation_no_double_dash", func(t *testing.T) {
		dir := t.TempDir()
		// 72 'a' + '-' + 17 'b' = 90 chars before .md.
		// With suffix "-plus-1" (len 7), maxFirst = 80 - 7 = 73, which lands right on '-'.
		longName := strings.Repeat("a", 72) + "-" + strings.Repeat("b", 17) + ".md"
		f1 := filepath.Join(dir, longName)
		f2 := filepath.Join(dir, "spec.md")
		if err := os.WriteFile(f1, []byte("# Long\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f2, []byte("# Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := saveReviewReportAt("", []string{f1, f2}, "", "", "# Long Multi Report\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt long multi failed: %v", err)
		}
		base := filepath.Base(p)
		if strings.Contains(base, "--plus-1") {
			t.Fatalf("truncated stem left trailing dash before suffix: %q", base)
		}
		wantBase := strings.Repeat("a", 72) + "-plus-1-" + expectedTS + ".md"
		if base != wantBase {
			t.Fatalf("got %q, want %q", base, wantBase)
		}
		stem := strings.TrimSuffix(base, "-"+expectedTS+".md")
		if len(stem) > maxReportStemLen {
			t.Fatalf("stem length %d exceeds maxReportStemLen %d: %q", len(stem), maxReportStemLen, stem)
		}
	})

	t.Run("multi_target_empty_sanitizing_stem", func(t *testing.T) {
		dir := t.TempDir()
		f1 := filepath.Join(dir, "!!!.md")
		f2 := filepath.Join(dir, "spec.md")
		p, err := saveReviewReportAt("", []string{f1, f2}, "", "", "# Empty Stem Multi\n", fixedTime)
		if err != nil {
			t.Fatalf("saveReviewReportAt empty-sanitizing multi failed: %v", err)
		}
		want := filepath.Join(dir, reviewReportsSubdir, "review-plus-1-"+expectedTS+".md")
		if p != want {
			t.Fatalf("got %q, want %q", p, want)
		}
	})
}

func TestAsyncGetReviewStructuredProgressAndNextAction(t *testing.T) {
	stage2Updated := make(chan struct{})
	proceedToStage3 := make(chan struct{})
	stage3Transitioned := make(chan struct{})
	proceedToStage3Progress := make(chan struct{})
	stage3Updated := make(chan struct{})
	release := make(chan struct{})

	fb := &fakeBackend{
		reviewFn: func(ctx context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
			req.OnProgress(review.ProgressEvent{Stage: "stage2", Message: "Stage 2 started"})
			req.OnProgress(review.ProgressEvent{
				Stage:     "stage2",
				Message:   "Stage 2: 2/3 reviewers done (1 timed out)",
				Completed: 2,
				Total:     3,
				TimedOut:  1,
			})
			close(stage2Updated)

			select {
			case <-proceedToStage3:
			case <-ctx.Done():
				return service.ReviewOutput{}, ctx.Err()
			}

			// Transitioning to stage3 must reset per-stage reviewer counters.
			req.OnProgress(review.ProgressEvent{Stage: "stage3", Message: "Stage 3 started"})
			close(stage3Transitioned)

			select {
			case <-proceedToStage3Progress:
			case <-ctx.Done():
				return service.ReviewOutput{}, ctx.Err()
			}

			req.OnProgress(review.ProgressEvent{
				Stage:     "stage3",
				Message:   "Stage 3: 1/2 challengers done",
				Completed: 1,
				Total:     2,
				TimedOut:  0,
			})
			close(stage3Updated)

			select {
			case <-release:
			case <-ctx.Done():
				return service.ReviewOutput{}, ctx.Err()
			}
			return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
		},
	}

	env := startInMemoryTestServer(t, Config{}, fb)
	ctx := context.Background()
	started := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})

	pollOnce := func() (getReviewStatusResponse, string) {
		t.Helper()
		res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      "skeptics_get_review",
			Arguments: map[string]any{"job_id": started.JobID, "wait_seconds": 0},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_get_review failed: err=%v res=%+v", err, res)
		}
		raw := firstText(t, res)
		var st getReviewStatusResponse
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatalf("unmarshal status: %v", err)
		}
		return st, raw
	}

	<-stage2Updated
	st2, _ := pollOnce()
	if st2.Status != "running" || st2.Stage != "stage2" {
		t.Fatalf("unexpected stage2 status: %+v", st2)
	}
	if st2.CompletedReviewers != 2 || st2.TotalReviewers != 3 || st2.TimedOutReviewers != 1 {
		t.Fatalf("stage2 counts = (%d, %d, %d), want (2, 3, 1)", st2.CompletedReviewers, st2.TotalReviewers, st2.TimedOutReviewers)
	}
	wantNextAction := "Poll skeptics_get_review again with wait_seconds=45 (Claude Code: stay <= 90 to avoid host auto-backgrounding; Antigravity: up to 120)."
	if st2.NextAction != wantNextAction {
		t.Fatalf("next_action = %q, want %q", st2.NextAction, wantNextAction)
	}

	close(proceedToStage3)
	<-stage3Transitioned
	st3Reset, raw3Reset := pollOnce()
	if st3Reset.Stage != "stage3" {
		t.Fatalf("expected stage3, got %+v", st3Reset)
	}
	if st3Reset.CompletedReviewers != 0 || st3Reset.TotalReviewers != 0 || st3Reset.TimedOutReviewers != 0 {
		t.Fatalf("expected counts reset to 0 on stage transition, got (%d, %d, %d)", st3Reset.CompletedReviewers, st3Reset.TotalReviewers, st3Reset.TimedOutReviewers)
	}
	if strings.Contains(raw3Reset, "completed_reviewers") || strings.Contains(raw3Reset, "total_reviewers") || strings.Contains(raw3Reset, "timed_out_reviewers") {
		t.Fatalf("expected zero counts to be omitted via omitempty, got JSON: %s", raw3Reset)
	}

	close(proceedToStage3Progress)
	<-stage3Updated
	st3, raw3 := pollOnce()
	if st3.CompletedReviewers != 1 || st3.TotalReviewers != 2 || st3.TimedOutReviewers != 0 {
		t.Fatalf("stage3 counts = (%d, %d, %d), want (1, 2, 0)", st3.CompletedReviewers, st3.TotalReviewers, st3.TimedOutReviewers)
	}
	if strings.Contains(raw3, "timed_out_reviewers") {
		t.Fatalf("expected timed_out_reviewers=0 to be omitted, got JSON: %s", raw3)
	}

	close(release)
	finalRes, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "skeptics_get_review",
		Arguments: map[string]any{"job_id": started.JobID, "wait_seconds": 5},
	})
	if err != nil || finalRes.IsError {
		t.Fatalf("final get failed: err=%v res=%+v", err, finalRes)
	}
}

func TestABRealLongPollReduction(t *testing.T) {
	// Use a 4ms unit (30s -> 120ms, 45s -> 180ms, 400s -> 1.6s) so Windows'
	// 15.625ms OS timer tick + -race overhead does not quantize 30*unit into
	// ~45*unit and skew the baseline poll count.
	const simulatedTotalUnits = 400
	const unit = 4 * time.Millisecond

	runScenario := func(t *testing.T, waitSec *int) (polls int) {
		t.Helper()
		fb := &fakeBackend{
			reviewFn: func(ctx context.Context, req service.ReviewRequest, _ io.Writer) (service.ReviewOutput, error) {
				start := time.Now()
				totalDur := time.Duration(simulatedTotalUnits) * unit
				// Emit 6 ProgressEvents during Stage 2 and 6 during Stage 3 across the 400ms run.
				req.OnProgress(review.ProgressEvent{Stage: "stage2", Message: "Stage 2 started"})
				for i := 1; i <= 6; i++ {
					select {
					case <-time.After(30 * unit):
					case <-ctx.Done():
						return service.ReviewOutput{}, ctx.Err()
					}
					req.OnProgress(review.ProgressEvent{
						Stage:     "stage2",
						Message:   fmt.Sprintf("Stage 2: %d/6 reviewers done", i),
						Completed: i,
						Total:     6,
					})
				}
				req.OnProgress(review.ProgressEvent{Stage: "stage3", Message: "Stage 3 started"})
				for i := 1; i <= 6; i++ {
					select {
					case <-time.After(30 * unit):
					case <-ctx.Done():
						return service.ReviewOutput{}, ctx.Err()
					}
					req.OnProgress(review.ProgressEvent{
						Stage:     "stage3",
						Message:   fmt.Sprintf("Stage 3: %d/6 challengers done", i),
						Completed: i,
						Total:     6,
					})
				}
				if rem := totalDur - time.Since(start); rem > 0 {
					select {
					case <-time.After(rem):
					case <-ctx.Done():
						return service.ReviewOutput{}, ctx.Err()
					}
				}
				return service.ReviewOutput{Result: review.Result{Mode: evidence.ModeBAR, Provider: "mock"}}, nil
			},
		}

		env := startInMemoryTestServer(t, Config{}, fb)
		env.srv.jobs.mu.Lock()
		env.srv.jobs.waitUnit = unit
		env.srv.jobs.mu.Unlock()

		ctx := context.Background()
		started := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})

		for {
			args := map[string]any{"job_id": started.JobID}
			if waitSec != nil {
				args["wait_seconds"] = *waitSec
			}
			res, err := env.clientSession.CallTool(ctx, &mcp.CallToolParams{
				Name:      "skeptics_get_review",
				Arguments: args,
			})
			if err != nil || res.IsError {
				t.Fatalf("skeptics_get_review poll #%d failed: err=%v res=%+v", polls+1, err, res)
			}
			polls++
			txt := firstText(t, res)
			if strings.Contains(txt, "# Skeptics' Council Review Report") {
				return polls
			}
			var st getReviewStatusResponse
			if err := json.Unmarshal([]byte(txt), &st); err != nil {
				t.Fatalf("unmarshal running status on poll #%d: %v", polls, err)
			}
			if st.Status != "running" {
				t.Fatalf("expected running status on poll #%d, got %+v", polls, st)
			}
			if st.NextAction == "" {
				t.Fatalf("expected non-empty next_action on poll #%d", polls)
			}
			if polls > 30 {
				t.Fatalf("exceeded 30 polls without completion")
			}
		}
	}

	w30 := 30
	w90 := 90
	w120 := 120

	pollsBaseline30 := runScenario(t, &w30)
	pollsDefault45 := runScenario(t, nil)
	pollsLong90 := runScenario(t, &w90)
	pollsMax120 := runScenario(t, &w120)

	red45 := float64(pollsBaseline30-pollsDefault45) / float64(pollsBaseline30) * 100
	red90 := float64(pollsBaseline30-pollsLong90) / float64(pollsBaseline30) * 100
	red120 := float64(pollsBaseline30-pollsMax120) / float64(pollsBaseline30) * 100

	t.Logf("A/B Real Long-Poll RPCs over 400s simulated run (12 ProgressEvents): baseline(30s)=%d, default(45s)=%d (-%.1f%%), long(90s)=%d (-%.1f%%), max(120s)=%d (-%.1f%%)",
		pollsBaseline30, pollsDefault45, red45, pollsLong90, red90, pollsMax120, red120)

	// Verify progress updates (12 events) did NOT cause premature poll wakeups.
	if pollsLong90 >= 8 {
		t.Fatalf("progress events appear to have caused premature poll wakeups: wait_seconds=90 took %d polls (expected <= 6)", pollsLong90)
	}
	if pollsMax120 >= 6 {
		t.Fatalf("progress events appear to have caused premature poll wakeups: wait_seconds=120 took %d polls (expected <= 5)", pollsMax120)
	}

	if red45 < 30.0 {
		t.Fatalf("expected >= 30%% poll reduction at default 45s vs baseline 30s, got %.1f%% (%d vs %d)", red45, pollsDefault45, pollsBaseline30)
	}
	if red90 < 50.0 {
		t.Fatalf("expected >= 50%% poll reduction at wait_seconds=90 vs baseline 30s, got %.1f%% (%d vs %d)", red90, pollsLong90, pollsBaseline30)
	}
	if red120 < 50.0 {
		t.Fatalf("expected >= 50%% poll reduction at wait_seconds=120 vs baseline 30s, got %.1f%% (%d vs %d)", red120, pollsMax120, pollsBaseline30)
	}
}

func TestMCPAsyncPlanCARAndBARIsolationMatrix(t *testing.T) {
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
		t.Run("skeptics_start_review/"+tc.name, func(t *testing.T) {
			svc := isolatedService()
			var targetCount, repoCount atomic.Int32
			svc.OnWorkspace = func(wsDir string) {
				targetCount.Store(int32(countMCPStagedFiles(t, wsDir, "targets")))
				repoCount.Store(int32(countMCPStagedFiles(t, wsDir, "repo")))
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

			if tc.wantErrPrefix != "" {
				res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
					Name:      "skeptics_start_review",
					Arguments: args,
				})
				if err != nil {
					t.Fatalf("skeptics_start_review protocol error: %v", err)
				}
				if !res.IsError || !strings.HasPrefix(firstText(t, res), tc.wantErrPrefix) {
					t.Fatalf("expected IsError with prefix %q, got IsError=%v text=%q", tc.wantErrPrefix, res.IsError, firstText(t, res))
				}
				return
			}

			started := mustStartAsyncReview(t, env.clientSession, args)
			finalRes, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
				Name: "skeptics_get_review",
				Arguments: map[string]any{
					"job_id":       started.JobID,
					"wait_seconds": 10,
				},
			})
			if err != nil || finalRes.IsError {
				t.Fatalf("skeptics_get_review failed: err=%v res=%+v", err, finalRes)
			}
			if len(finalRes.Content) != 2 {
				t.Fatalf("expected 2 content blocks (MD + JSON), got %d", len(finalRes.Content))
			}
			jsonBlock, ok := finalRes.Content[1].(*mcp.TextContent)
			if !ok {
				t.Fatalf("expected 2nd block *mcp.TextContent, got %T", finalRes.Content[1])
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
			if targetCount.Load() == 0 {
				t.Fatalf("expected RoleTarget > 0, got 0")
			}
			if tc.wantRepoFiles && repoCount.Load() == 0 {
				t.Fatalf("expected RoleRepo > 0, got 0")
			}
			if !tc.wantRepoFiles && repoCount.Load() != 0 {
				t.Fatalf("expected ZERO RoleRepo files, got %d", repoCount.Load())
			}
		})
	}

	// Also verify no-roots async skeptics_start_review stays strictly BAR when repo is omitted.
	t.Run("no_roots/auto_spec_omitted_repo_stays_BAR", func(t *testing.T) {
		svc := isolatedService()
		var repoCount atomic.Int32
		svc.OnWorkspace = func(wsDir string) {
			repoCount.Store(int32(countMCPStagedFiles(t, wsDir, "repo")))
		}
		env := startInMemoryTestServer(t, Config{}, svc)

		started := mustStartAsyncReview(t, env.clientSession, map[string]any{
			"targets":      []string{specPath},
			"mode":         "auto",
			"profile":      "ci",
			"charters":     []string{"intent-requirements"},
			"include_json": true,
		})
		finalRes, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_get_review",
			Arguments: map[string]any{
				"job_id":       started.JobID,
				"wait_seconds": 10,
			},
		})
		if err != nil || finalRes.IsError {
			t.Fatalf("skeptics_get_review failed: err=%v res=%+v", err, finalRes)
		}
		jsonBlock, ok := finalRes.Content[1].(*mcp.TextContent)
		if !ok {
			t.Fatalf("expected 2nd block *mcp.TextContent, got %T", finalRes.Content[1])
		}
		var jr report.JSONReport
		if err := json.Unmarshal([]byte(jsonBlock.Text), &jr); err != nil {
			t.Fatalf("unmarshal JSONReport: %v", err)
		}
		if jr.Mode != "bar" {
			t.Fatalf("no-roots async review mode = %q, want %q", jr.Mode, "bar")
		}
		if repoCount.Load() != 0 {
			t.Fatalf("expected ZERO RoleRepo files, got %d", repoCount.Load())
		}
	})
}

func TestResolveWaitSeconds(t *testing.T) {
	intPtr := func(v int) *int { return &v }

	tests := []struct {
		name    string
		raw     *int
		want    int
		wantErr error
	}{
		{name: "nil defaults to 45", raw: nil, want: 45},
		{name: "zero immediate poll", raw: intPtr(0), want: 0},
		{name: "recommended claude max 90", raw: intPtr(90), want: 90},
		{name: "max 120", raw: intPtr(120), want: 120},
		{name: "negative -1 rejected", raw: intPtr(-1), wantErr: secerr.ErrValidation},
		{name: "above max 121 rejected", raw: intPtr(121), wantErr: secerr.ErrValidation},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveWaitSeconds(tc.raw)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("resolveWaitSeconds(%v) err = %v, want %v", tc.raw, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveWaitSeconds(%v) unexpected err: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("resolveWaitSeconds(%v) = %d, want %d", tc.raw, got, tc.want)
			}
		})
	}
}

func TestPreparedReviewToEstimateRequestParity(t *testing.T) {
	maxRev := 4
	maxRet := 2
	maxConc := 3
	prep := preparedReview{
		req: service.ReviewRequest{
			ConfigPath:     "/trusted/skeptics.yaml",
			Mode:           "car",
			Kind:           "copy",
			RepoRoot:       "/workspace/repo",
			Targets:        []string{"/workspace/repo/spec.md", "/workspace/repo/plan.md"},
			DiffSpec:       "HEAD~1..HEAD",
			Rules:           []string{"/workspace/repo/rules.md"},
			FocusPaths:      []string{"internal/mcpserver"},
			ExcludeGlobs:    []string{"fixtures/*.json"},
			Task:            "verify invariants",
			TaskFile:        "/workspace/repo/task.md",
			MaxInlineBytes:  256 << 10,
			SectionMaxBytes: 16 << 10,
			KeepStage:       true,
			Profile:        "fast",
			Provider:       "mock",
			Model:          "mock-v1",
			Timeout:        4 * time.Minute,
			MaxRetries:     &maxRet,
			Charters:       []string{"adversarial-tester", "security-auditor"},
			MaxReviewers:   &maxRev,
			MaxConcurrency: &maxConc,
			Lite:           true,
			AccessPolicy:   review.AccessInline,
			RootPolicy: evidence.RootPolicy{
				Enforce: true,
				Roots:   []string{"/workspace"},
			},
			InitialWarnings: []string{"targets[0] fell back to current working directory"},
		},
		includeJSON:  true,
		reportRoot:   "/workspace",
		reportRelDir: "docs/reviews",
	}

	est := prep.toEstimateRequest()

	estVal := reflect.ValueOf(est)
	estType := estVal.Type()
	reqVal := reflect.ValueOf(prep.req)

	for i := 0; i < estType.NumField(); i++ {
		field := estType.Field(i)
		if !field.IsExported() {
			continue
		}
		got := estVal.Field(i)
		if got.IsZero() {
			t.Fatalf("EstimateRequest.%s is zero; populate prep.req and forward it in toEstimateRequest()", field.Name)
		}
		want := reqVal.FieldByName(field.Name)
		if !want.IsValid() {
			t.Fatalf("ReviewRequest missing matching field %s present on EstimateRequest", field.Name)
		}
		if !reflect.DeepEqual(got.Interface(), want.Interface()) {
			t.Fatalf("EstimateRequest.%s = %#v, want %#v", field.Name, got.Interface(), want.Interface())
		}
	}
}

func TestStartReviewMessage_ExplicitBlockingGuidance(t *testing.T) {
	msg := startReviewMessage()
	if !strings.Contains(msg, "NOT be notified automatically") {
		t.Fatalf("startReviewMessage missing no-notification warning: %q", msg)
	}
	if !strings.Contains(msg, waitSecondsGuidance()) {
		t.Fatalf("startReviewMessage must include waitSecondsGuidance() %q, got: %q", waitSecondsGuidance(), msg)
	}

	env := startInMemoryTestServer(t, Config{}, &fakeBackend{})
	started := mustStartAsyncReview(t, env.clientSession, map[string]any{"mode": "bar"})
	if started.Message != msg {
		t.Fatalf("skeptics_start_review message = %q, want %q", started.Message, msg)
	}
}

func TestStartReviewFailFastInlineBudget(t *testing.T) {
	rootDir := t.TempDir()
	// Two ~300 KiB files: each stays below MaxFileBytes (512 KiB) so staging
	// succeeds, while their combined inline payload (~600 KiB) exceeds the
	// 512 KiB default MaxInlineBytes budget.
	partContent := strings.Repeat("# Section\nThis is a large plan line.\n", 8500)
	if len(partContent) <= 280<<10 || len(partContent) >= 512<<10 {
		t.Fatalf("partContent size unexpected: %d bytes", len(partContent))
	}
	target1 := filepath.Join(rootDir, "huge-plan-part1.md")
	target2 := filepath.Join(rootDir, "huge-plan-part2.md")
	if err := os.WriteFile(target1, []byte(partContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target2, []byte(partContent), 0o644); err != nil {
		t.Fatal(err)
	}
	oversizedTargets := []string{target1, target2}

	t.Run("explicit_bar_oversized_fails_fast_no_job_id", func(t *testing.T) {
		env := startInMemoryTestServer(t, Config{Roots: []string{rootDir}}, isolatedService())
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_start_review",
			Arguments: map[string]any{
				"targets":  oversizedTargets,
				"mode":     "bar",
				"provider": "mock",
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if !res.IsError {
			t.Fatalf("expected IsError=true, got: %s", firstText(t, res))
		}
		txt := firstText(t, res)
		if !strings.HasPrefix(txt, "[validation]") {
			t.Fatalf("expected [validation] prefix, got: %s", txt)
		}
		if !strings.Contains(txt, "measured total:") || !strings.Contains(txt, "framing") || !strings.Contains(txt, "targets") {
			t.Fatalf("expected exact byte breakdown in error, got: %s", txt)
		}
		if strings.Contains(txt, "job_id") || strings.Contains(txt, "rev_") {
			t.Fatalf("fail-fast error must not contain job_id, got: %s", txt)
		}
		env.srv.jobs.mu.Lock()
		nJobs := len(env.srv.jobs.jobs)
		env.srv.jobs.mu.Unlock()
		if nJobs != 0 {
			t.Fatalf("expected 0 jobs created on fail-fast, got %d", nJobs)
		}
	})

	t.Run("auto_without_repo_oversized_fails_fast_no_job_id", func(t *testing.T) {
		env := startInMemoryTestServer(t, Config{Roots: []string{rootDir}}, isolatedService())
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_start_review",
			Arguments: map[string]any{
				"targets":  oversizedTargets,
				"provider": "mock",
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if !res.IsError {
			t.Fatalf("expected IsError=true, got: %s", firstText(t, res))
		}
		txt := firstText(t, res)
		if !strings.HasPrefix(txt, "[validation]") || !strings.Contains(txt, "measured total:") {
			t.Fatalf("expected [validation] + breakdown, got: %s", txt)
		}
		if strings.Contains(txt, "job_id") || strings.Contains(txt, "rev_") {
			t.Fatalf("fail-fast error must not contain job_id, got: %s", txt)
		}
		env.srv.jobs.mu.Lock()
		nJobs := len(env.srv.jobs.jobs)
		env.srv.jobs.mu.Unlock()
		if nJobs != 0 {
			t.Fatalf("expected 0 jobs created on fail-fast, got %d", nJobs)
		}
	})

	t.Run("mcp_estimate_oversized_fails_fast", func(t *testing.T) {
		env := startInMemoryTestServer(t, Config{Roots: []string{rootDir}}, isolatedService())
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_estimate",
			Arguments: map[string]any{
				"targets":  oversizedTargets,
				"mode":     "bar",
				"provider": "mock",
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if !res.IsError {
			t.Fatalf("expected IsError=true, got: %s", firstText(t, res))
		}
		txt := firstText(t, res)
		if !strings.HasPrefix(txt, "[validation]") || !strings.Contains(txt, "measured total:") {
			t.Fatalf("expected [validation] + breakdown, got: %s", txt)
		}
	})

	t.Run("full_reviewSem_runs_preflight_before_busy", func(t *testing.T) {
		env := startInMemoryTestServer(t, Config{
			Roots:                []string{rootDir},
			MaxConcurrentReviews: 1,
		}, isolatedService())
		// Occupy the only reviewSem slot.
		env.srv.reviewSem <- struct{}{}
		defer func() { <-env.srv.reviewSem }()

		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_start_review",
			Arguments: map[string]any{
				"targets":  oversizedTargets,
				"mode":     "bar",
				"provider": "mock",
			},
		})
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		if !res.IsError {
			t.Fatalf("expected IsError=true, got: %s", firstText(t, res))
		}
		txt := firstText(t, res)
		if !strings.HasPrefix(txt, "[validation]") || !strings.Contains(txt, "measured total:") {
			t.Fatalf("expected [validation] + breakdown before reviewSem [busy], got: %s", txt)
		}
		if strings.Contains(txt, "[busy]") {
			t.Fatalf("must fail with [validation], not [busy]: %s", txt)
		}
		env.srv.jobs.mu.Lock()
		nJobs := len(env.srv.jobs.jobs)
		env.srv.jobs.mu.Unlock()
		if nJobs != 0 {
			t.Fatalf("expected 0 jobs created, got %d", nJobs)
		}
	})

	t.Run("auto_with_repo_car_large_target_not_falsely_rejected", func(t *testing.T) {
		repoDir := filepath.Join(rootDir, "car-repo")
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		repoTarget1 := filepath.Join(repoDir, "large-plan-1.md")
		repoTarget2 := filepath.Join(repoDir, "large-plan-2.md")
		if err := os.WriteFile(repoTarget1, []byte(partContent), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(repoTarget2, []byte(partContent), 0o644); err != nil {
			t.Fatal(err)
		}
		// Use a real Service with a fake read-only provider (SupportsReadOnlyTools=true) so CAR resolves to read-only.
		svc := isolatedService()
		svc.ProviderFactory = func(_ provider.ProviderConfig) (provider.Provider, error) {
			return &fakeReadOnlyProvider{}, nil
		}
		env := startInMemoryTestServer(t, Config{Roots: []string{rootDir}}, svc)
		started := mustStartAsyncReview(t, env.clientSession, map[string]any{
			"repo":     repoDir,
			"targets":  []string{repoTarget1, repoTarget2},
			"provider": "mock",
		})
		if started.Status != "running" {
			t.Fatalf("expected running status for CAR read-only large target, got %+v", started)
		}
		// Cancel so background job cleans up immediately.
		_, _ = env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "skeptics_cancel_review",
			Arguments: map[string]any{"job_id": started.JobID},
		})
	})
}

type fakeReadOnlyProvider struct{}

func (f *fakeReadOnlyProvider) Name() string { return "fake-ro" }
func (f *fakeReadOnlyProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{SupportsReadOnlyTools: true}
}
func (f *fakeReadOnlyProvider) Invoke(ctx context.Context, _ provider.InvokeRequest) (provider.InvokeResponse, error) {
	<-ctx.Done()
	return provider.InvokeResponse{}, ctx.Err()
}

func TestMCPLeanInlineReport_AsyncGetReview(t *testing.T) {
	largeRes := makeLargeReviewResult(30)
	fullLargeMD := report.RenderMarkdown(largeRes)
	if len(fullLargeMD) <= MaxInlineMCPReportBytes {
		t.Fatalf("test fixture must exceed MaxInlineMCPReportBytes (%d), got %d bytes", MaxInlineMCPReportBytes, len(fullLargeMD))
	}

	t.Run("save_reports_true_over_24KiB_returns_lean_summary_via_get_review", func(t *testing.T) {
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
		started := mustStartAsyncReview(t, env.clientSession, map[string]any{
			"targets": []string{target},
			"mode":    "bar",
		})
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_get_review",
			Arguments: map[string]any{
				"job_id":       started.JobID,
				"wait_seconds": 5,
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_get_review failed: err=%v res=%+v", err, res)
		}
		got := firstText(t, res)
		if len(got) > MaxInlineMCPReportBytes {
			t.Fatalf("async inline MCP text len = %d, exceeds MaxInlineMCPReportBytes (%d)", len(got), MaxInlineMCPReportBytes)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("async inline MCP text contains invalid UTF-8")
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
				t.Errorf("expected async lean inline MCP response to contain %q", want)
			}
		}
		if strings.Contains(got, "## Findings (Actionable)") {
			t.Errorf("expected async lean inline MCP response to omit verbose Findings section")
		}
	})

	t.Run("save_reports_false_over_24KiB_returns_full_markdown_via_get_review", func(t *testing.T) {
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
		started := mustStartAsyncReview(t, env.clientSession, map[string]any{
			"targets": []string{target},
			"mode":    "bar",
		})
		res, err := env.clientSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "skeptics_get_review",
			Arguments: map[string]any{
				"job_id":       started.JobID,
				"wait_seconds": 5,
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("skeptics_get_review failed: err=%v res=%+v", err, res)
		}
		got := firstText(t, res)
		if got != fullLargeMD {
			t.Fatalf("expected full Markdown unchanged via get_review when SaveReports=false (got %d bytes, want %d bytes)", len(got), len(fullLargeMD))
		}
	})
}
