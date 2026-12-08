package mcpserver

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pruuk/council_of_skeptics/internal/review"
)

const totalReviewStages = 5

func stageProgressValue(stage string) (float64, bool) {
	switch stage {
	case "stage1":
		return 1, true
	case "stage2":
		return 2, true
	case "stage3":
		return 3, true
	case "stage4":
		return 4, true
	case "stage5":
		return 5, true
	default:
		return 0, false
	}
}

// progressEmitter emits strictly monotonic best-effort MCP notifications/progress
// events for a single skeptics_review tool invocation.
type progressEmitter struct {
	mu           sync.Mutex
	ctx          context.Context
	session      *mcp.ServerSession
	token        any
	stderr       io.Writer
	lastProgress float64
}

func newProgressEmitter(ctx context.Context, req *mcp.CallToolRequest, stderr io.Writer) *progressEmitter {
	if req == nil || req.Session == nil || req.Params == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	return &progressEmitter{
		ctx:     ctx,
		session: req.Session,
		token:   token,
		stderr:  stderr,
	}
}

func (p *progressEmitter) Emit(ev review.ProgressEvent) {
	if p == nil || p.session == nil || p.token == nil {
		return
	}
	prog, ok := stageProgressValue(ev.Stage)
	if !ok {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.ctx != nil && p.ctx.Err() != nil {
		return
	}
	if prog <= p.lastProgress {
		return
	}
	p.lastProgress = prog

	err := p.session.NotifyProgress(p.ctx, &mcp.ProgressNotificationParams{
		ProgressToken: p.token,
		Progress:      prog,
		Total:         totalReviewStages,
		Message:       ev.Message,
	})
	if err != nil && p.stderr != nil {
		fmt.Fprintf(p.stderr, "skeptics: warning: progress notification (%s) failed: %v\n", ev.Stage, err)
	}
}
