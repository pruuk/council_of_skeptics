package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pruuk/council_of_skeptics/internal/report"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
	"github.com/pruuk/council_of_skeptics/internal/service"
)

const (
	maxFinishedJobs                 = 32
	finishedJobTTL                  = time.Hour
	maxActiveAsyncJobs              = 16
	defaultWaitSeconds              = 45
	recommendedClaudeMaxWaitSeconds = 90
	maxWaitSeconds                  = 120
	defaultCancelWaitTimeout        = 5 * time.Second
)

func resolveWaitSeconds(raw *int) (int, error) {
	if raw == nil {
		return defaultWaitSeconds, nil
	}
	if *raw < 0 || *raw > maxWaitSeconds {
		return 0, fmt.Errorf("%w: wait_seconds must be between 0 and %d (got %d)", secerr.ErrValidation, maxWaitSeconds, *raw)
	}
	return *raw, nil
}

func waitSecondsGuidance() string {
	return fmt.Sprintf(
		"Poll skeptics_get_review again with wait_seconds=%d (Claude Code: stay <= %d to avoid host auto-backgrounding; Antigravity: up to %d).",
		defaultWaitSeconds, recommendedClaudeMaxWaitSeconds, maxWaitSeconds,
	)
}

func startReviewMessage() string {
	return "Review started in background. You will NOT be notified automatically when it finishes; call skeptics_get_review now to wait for results. " + waitSecondsGuidance()
}

func (p preparedReview) toEstimateRequest() service.EstimateRequest {
	return service.EstimateRequest{
		ConfigPath:     p.req.ConfigPath,
		Mode:           p.req.Mode,
		Kind:           p.req.Kind,
		RepoRoot:       p.req.RepoRoot,
		Targets:        p.req.Targets,
		DiffSpec:       p.req.DiffSpec,
		Rules:           p.req.Rules,
		FocusPaths:      p.req.FocusPaths,
		ExcludeGlobs:    p.req.ExcludeGlobs,
		Task:            p.req.Task,
		TaskFile:        p.req.TaskFile,
		MaxInlineBytes:  p.req.MaxInlineBytes,
		SectionMaxBytes: p.req.SectionMaxBytes,
		KeepStage:       p.req.KeepStage,
		Profile:        p.req.Profile,
		Provider:       p.req.Provider,
		Model:          p.req.Model,
		Timeout:        p.req.Timeout,
		MaxRetries:     p.req.MaxRetries,
		Charters:       p.req.Charters,
		MaxReviewers:   p.req.MaxReviewers,
		Lite:            p.req.Lite,
		AccessPolicy:    p.req.AccessPolicy,
		RootPolicy:      p.req.RootPolicy,
		InitialWarnings: p.req.InitialWarnings,
	}
}

type reviewJob struct {
	id                 string
	status             string // "running" | "canceling" | "completed" | "failed" | "canceled"
	cancelRequested    bool
	stage              string // "starting" | "stage1" | "stage2" | "stage3" | "stage4"
	message            string
	completedReviewers int
	totalReviewers     int
	timedOutReviewers  int
	startedAt          time.Time
	finishedAt         time.Time
	finishSeq          uint64
	includeJSON        bool
	markdown           string
	jsonReport         string
	err                error
	cancel             context.CancelFunc
	done               chan struct{}
}

type jobStore struct {
	mu                sync.Mutex
	jobs              map[string]*reviewJob
	shuttingDown      bool
	finishSeq         uint64
	cancelWaitTimeout time.Duration
	waitUnit          time.Duration
	renderJSON        func(review.Result) ([]byte, error)
}

func newJobStore() *jobStore {
	return &jobStore{
		jobs:              make(map[string]*reviewJob),
		cancelWaitTimeout: defaultCancelWaitTimeout,
		waitUnit:          time.Second,
		renderJSON:        report.RenderJSON,
	}
}

func isTerminalStatus(status string) bool {
	return status == "completed" || status == "failed" || status == "canceled"
}

func generateJobID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate job id: %w", err)
	}
	return "rev_" + hex.EncodeToString(b[:]), nil
}

func (js *jobStore) beginShutdown() {
	js.mu.Lock()
	js.shuttingDown = true
	js.mu.Unlock()
}

func (js *jobStore) activeCountLocked() int {
	count := 0
	for _, j := range js.jobs {
		if !isTerminalStatus(j.status) {
			count++
		}
	}
	return count
}

func (js *jobStore) pruneLocked(now time.Time) {
	var finished []*reviewJob
	for id, j := range js.jobs {
		if !isTerminalStatus(j.status) {
			continue
		}
		if !j.finishedAt.IsZero() && now.Sub(j.finishedAt) >= finishedJobTTL {
			delete(js.jobs, id)
			continue
		}
		finished = append(finished, j)
	}
	if len(finished) <= maxFinishedJobs {
		return
	}
	sort.Slice(finished, func(i, k int) bool {
		if !finished[i].finishedAt.Equal(finished[k].finishedAt) {
			return finished[i].finishedAt.Before(finished[k].finishedAt)
		}
		return finished[i].finishSeq < finished[k].finishSeq
	})
	evictCount := len(finished) - maxFinishedJobs
	for i := 0; i < evictCount; i++ {
		delete(js.jobs, finished[i].id)
	}
}

func (js *jobStore) updateProgress(job *reviewJob, ev review.ProgressEvent) {
	if strings.TrimSpace(ev.Stage) == "" {
		return
	}
	js.mu.Lock()
	defer js.mu.Unlock()
	if job.status != "running" {
		return
	}
	if ev.Stage != job.stage {
		job.stage = ev.Stage
		job.completedReviewers = 0
		job.totalReviewers = 0
		job.timedOutReviewers = 0
	}
	job.message = ev.Message
	if ev.Total > 0 || ev.Completed > 0 || ev.TimedOut > 0 {
		job.completedReviewers = ev.Completed
		job.totalReviewers = ev.Total
		job.timedOutReviewers = ev.TimedOut
	}
}

func (js *jobStore) finishJob(job *reviewJob, jobCtx context.Context, markdown, jsonReport string, runErr error) {
	js.mu.Lock()
	defer js.mu.Unlock()

	if job.cancelRequested || jobCtx.Err() != nil || errors.Is(runErr, context.Canceled) || errors.Is(runErr, secerr.ErrInterrupted) {
		job.status = "canceled"
		job.markdown = ""
		job.jsonReport = ""
		switch {
		case runErr != nil && errors.Is(runErr, context.Canceled):
			job.err = runErr
		case runErr != nil:
			job.err = fmt.Errorf("%w: %v", context.Canceled, runErr)
		default:
			job.err = fmt.Errorf("%w: review job canceled", context.Canceled)
		}
	} else if runErr != nil {
		job.status = "failed"
		job.markdown = ""
		job.jsonReport = ""
		job.err = runErr
	} else {
		job.status = "completed"
		job.markdown = markdown
		job.jsonReport = jsonReport
		job.err = nil
	}

	now := time.Now()
	job.finishedAt = now
	js.finishSeq++
	job.finishSeq = js.finishSeq
	js.pruneLocked(now)
}

type startReviewResponse struct {
	JobID   string `json:"job_id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type getReviewStatusResponse struct {
	JobID              string `json:"job_id"`
	Status             string `json:"status"`
	Stage              string `json:"stage"`
	Message            string `json:"message"`
	ElapsedMS          int64  `json:"elapsed_ms"`
	CompletedReviewers int    `json:"completed_reviewers,omitempty"`
	TotalReviewers     int    `json:"total_reviewers,omitempty"`
	TimedOutReviewers  int    `json:"timed_out_reviewers,omitempty"`
	NextAction         string `json:"next_action,omitempty"`
}

type cancelReviewResponse struct {
	JobID  string `json:"job_id"`
	Status string `json:"status"`
}

type getReviewInput struct {
	JobID       string `json:"job_id"`
	WaitSeconds *int   `json:"wait_seconds,omitempty"`
}

type cancelReviewInput struct {
	JobID string `json:"job_id"`
}

func (s *Server) executeAsyncReviewSafe(jobCtx context.Context, prep preparedReview, job *reviewJob) (md, jsonStr string, runErr error) {
	defer func() {
		if r := recover(); r != nil {
			runErr = fmt.Errorf("review panicked: %v", r)
			md = ""
			jsonStr = ""
		}
	}()

	req := prep.req
	req.OnProgress = func(ev review.ProgressEvent) {
		s.jobs.updateProgress(job, ev)
	}

	out, err := s.backend.Review(jobCtx, req, s.stderr)
	if err != nil {
		return "", "", err
	}
	if jobCtx.Err() != nil {
		return "", "", jobCtx.Err()
	}

	return s.renderReviewContent(out.Result, prep.includeJSON, prep.req.RepoRoot, prep.req.Targets, prep.reportRoot, prep.reportRelDir)
}

func (s *Server) handleStartReview(ctx context.Context, _ *mcp.CallToolRequest, in reviewInput) (*mcp.CallToolResult, any, error) {
	s.activeHandlers.Add(1)
	defer s.activeHandlers.Done()

	callCtx, cancel := mergeContext(ctx, s.getBaseCtx())
	defer cancel()

	if err := callCtx.Err(); err != nil {
		return toolErrorResult(err)
	}

	prep, err := s.prepareReviewCall(in)
	if err != nil {
		return toolErrorResult(err)
	}

	// Advisory pre-Estimate guard: fail fast if shutting down or the active
	// async job safety cap is already reached so we skip staging/Estimate work.
	// The authoritative lock check and reviewSem acquire remain below after
	// Estimate so callers still receive fast [validation] feedback before
	// [busy] on reviewSem and there is no TOCTOU window.
	s.jobs.mu.Lock()
	if s.jobs.shuttingDown {
		s.jobs.mu.Unlock()
		return toolErrorResult(fmt.Errorf("%w: server is shutting down", context.Canceled))
	}
	if s.jobs.activeCountLocked() >= maxActiveAsyncJobs {
		s.jobs.mu.Unlock()
		return toolErrorResult(ErrBusy)
	}
	s.jobs.mu.Unlock()

	if _, err := s.backend.Estimate(callCtx, prep.toEstimateRequest(), s.stderr); err != nil {
		return toolErrorResult(err)
	}

	jobID, err := generateJobID()
	if err != nil {
		return toolErrorResult(err)
	}

	jobCtx, jobCancel := context.WithCancel(s.getBaseCtx())

	s.jobs.mu.Lock()
	now := time.Now()
	s.jobs.pruneLocked(now)

	if s.jobs.shuttingDown {
		s.jobs.mu.Unlock()
		jobCancel()
		return toolErrorResult(fmt.Errorf("%w: server is shutting down", context.Canceled))
	}
	if s.jobs.activeCountLocked() >= maxActiveAsyncJobs {
		s.jobs.mu.Unlock()
		jobCancel()
		return toolErrorResult(ErrBusy)
	}

	semHeld := false
	if s.reviewSem != nil {
		select {
		case s.reviewSem <- struct{}{}:
			semHeld = true
		default:
			s.jobs.mu.Unlock()
			jobCancel()
			return toolErrorResult(ErrBusy)
		}
	}

	job := &reviewJob{
		id:          jobID,
		status:      "running",
		stage:       "starting",
		message:     "Starting review...",
		startedAt:   now,
		includeJSON: prep.includeJSON,
		cancel:      jobCancel,
		done:        make(chan struct{}),
	}
	s.jobs.jobs[jobID] = job
	s.activeHandlers.Add(1)
	s.jobs.mu.Unlock()

	go func() {
		defer s.activeHandlers.Done()
		defer close(job.done)
		defer jobCancel()
		if semHeld {
			defer func() { <-s.reviewSem }()
		}
		md, jsonStr, runErr := s.executeAsyncReviewSafe(jobCtx, prep, job)
		s.jobs.finishJob(job, jobCtx, md, jsonStr, runErr)
	}()

	return marshalJSONToolResult(startReviewResponse{
		JobID:   jobID,
		Status:  "running",
		Message: startReviewMessage(),
	})
}

func (s *Server) handleGetReview(ctx context.Context, _ *mcp.CallToolRequest, in getReviewInput) (*mcp.CallToolResult, any, error) {
	s.activeHandlers.Add(1)
	defer s.activeHandlers.Done()

	callCtx, cancel := mergeContext(ctx, s.getBaseCtx())
	defer cancel()

	if strings.TrimSpace(in.JobID) == "" {
		return toolErrorResult(fmt.Errorf("%w: job_id must not be empty or whitespace", secerr.ErrValidation))
	}
	waitSec, err := resolveWaitSeconds(in.WaitSeconds)
	if err != nil {
		return toolErrorResult(err)
	}

	s.jobs.mu.Lock()
	s.jobs.pruneLocked(time.Now())
	job, ok := s.jobs.jobs[in.JobID]
	var status string
	var doneCh chan struct{}
	waitUnit := s.jobs.waitUnit
	if waitUnit <= 0 {
		waitUnit = time.Second
	}
	if ok {
		status = job.status
		doneCh = job.done
	}
	s.jobs.mu.Unlock()

	if !ok {
		return toolErrorResult(fmt.Errorf("%w: unknown or expired job_id %q", secerr.ErrValidation, in.JobID))
	}

	if !isTerminalStatus(status) && waitSec > 0 {
		timer := time.NewTimer(time.Duration(waitSec) * waitUnit)
		defer timer.Stop()
		select {
		case <-doneCh:
		case <-timer.C:
		case <-callCtx.Done():
			return toolErrorResult(callCtx.Err())
		}
	}

	s.jobs.mu.Lock()
	status = job.status
	stage := job.stage
	message := job.message
	completedReviewers := job.completedReviewers
	totalReviewers := job.totalReviewers
	timedOutReviewers := job.timedOutReviewers
	startedAt := job.startedAt
	includeJSON := job.includeJSON
	md := job.markdown
	jsonReport := job.jsonReport
	jobErr := job.err
	s.jobs.mu.Unlock()

	switch status {
	case "running", "canceling":
		nextAction := ""
		if status == "running" {
			nextAction = waitSecondsGuidance()
		}
		return marshalJSONToolResult(getReviewStatusResponse{
			JobID:              in.JobID,
			Status:             status,
			Stage:              stage,
			Message:            message,
			ElapsedMS:          time.Since(startedAt).Milliseconds(),
			CompletedReviewers: completedReviewers,
			TotalReviewers:     totalReviewers,
			TimedOutReviewers:  timedOutReviewers,
			NextAction:         nextAction,
		})
	case "completed":
		return &mcp.CallToolResult{
			Content: reviewResultContent(md, jsonReport, includeJSON),
		}, nil, nil
	default:
		if jobErr == nil {
			jobErr = fmt.Errorf("review job ended with status %q", status)
		}
		return toolErrorResult(jobErr)
	}
}

func (s *Server) handleCancelReview(ctx context.Context, _ *mcp.CallToolRequest, in cancelReviewInput) (*mcp.CallToolResult, any, error) {
	s.activeHandlers.Add(1)
	defer s.activeHandlers.Done()

	callCtx, cancel := mergeContext(ctx, s.getBaseCtx())
	defer cancel()

	if strings.TrimSpace(in.JobID) == "" {
		return toolErrorResult(fmt.Errorf("%w: job_id must not be empty or whitespace", secerr.ErrValidation))
	}

	s.jobs.mu.Lock()
	s.jobs.pruneLocked(time.Now())
	job, ok := s.jobs.jobs[in.JobID]
	if !ok {
		s.jobs.mu.Unlock()
		return toolErrorResult(fmt.Errorf("%w: unknown or expired job_id %q", secerr.ErrValidation, in.JobID))
	}

	var cancelFn context.CancelFunc
	var doneCh chan struct{}
	var terminalStatus string
	switch job.status {
	case "running":
		job.cancelRequested = true
		job.status = "canceling"
		cancelFn = job.cancel
		doneCh = job.done
	case "canceling":
		doneCh = job.done
	default:
		terminalStatus = job.status
	}
	waitTimeout := s.jobs.cancelWaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultCancelWaitTimeout
	}
	s.jobs.mu.Unlock()

	if terminalStatus != "" {
		return marshalJSONToolResult(cancelReviewResponse{
			JobID:  in.JobID,
			Status: terminalStatus,
		})
	}

	if cancelFn != nil {
		cancelFn()
	}

	timer := time.NewTimer(waitTimeout)
	defer timer.Stop()
	select {
	case <-doneCh:
	case <-timer.C:
	case <-callCtx.Done():
		return toolErrorResult(callCtx.Err())
	}

	s.jobs.mu.Lock()
	finalStatus := job.status
	s.jobs.mu.Unlock()

	return marshalJSONToolResult(cancelReviewResponse{
		JobID:  in.JobID,
		Status: finalStatus,
	})
}

func marshalJSONToolResult(v any) (*mcp.CallToolResult, any, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolErrorResult(err)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(data)},
		},
	}, nil, nil
}
