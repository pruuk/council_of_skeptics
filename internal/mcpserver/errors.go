package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pruuk/council_of_skeptics/internal/provider"
	"github.com/pruuk/council_of_skeptics/internal/review"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// ErrBusy indicates that --max-concurrent-reviews has been reached and a new
// skeptics_review call was rejected fail-fast.
var ErrBusy = errors.New("server busy: max concurrent reviews reached")

// ErrorCategory maps an error to one of 8 deterministic MCP tool error
// categories using strict precedence:
//
//  1. canceled       (context.Canceled / secerr.ErrInterrupted)
//  2. timeout        (context.DeadlineExceeded / provider.ErrTimeout)
//  3. busy           (ErrBusy)
//  4. trust_boundary (secerr.ErrTrustBoundary)
//  5. isolation      (secerr.ErrIsolation)
//  6. validation     (secerr.ErrValidation)
//  7. provider       (provider.Err* / review.ErrSemanticValidation)
//  8. internal       (fallback)
func ErrorCategory(err error) string {
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(err, secerr.ErrInterrupted):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, provider.ErrTimeout):
		return "timeout"
	case errors.Is(err, ErrBusy):
		return "busy"
	case errors.Is(err, secerr.ErrTrustBoundary):
		return "trust_boundary"
	case errors.Is(err, secerr.ErrIsolation):
		return "isolation"
	case errors.Is(err, secerr.ErrValidation):
		return "validation"
	case errors.Is(err, provider.ErrRateLimited),
		errors.Is(err, provider.ErrAuth),
		errors.Is(err, provider.ErrUnavailable),
		errors.Is(err, provider.ErrSchemaValidation),
		errors.Is(err, review.ErrSemanticValidation):
		return "provider"
	default:
		return "internal"
	}
}

func toolErrorResult(err error) (*mcp.CallToolResult, any, error) {
	cat := ErrorCategory(err)
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			&mcp.TextContent{
				Text: fmt.Sprintf("[%s] %s", cat, err.Error()),
			},
		},
	}, nil, nil
}
