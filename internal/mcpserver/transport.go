package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

type readChunk struct {
	data []byte
	err  error
}

// cancelableReadCloser adapts an io.Reader into an io.ReadCloser whose Read
// unblocks immediately on ctx cancellation or Close() without closing the
// caller-owned underlying reader.
type cancelableReadCloser struct {
	ctx    context.Context
	cancel context.CancelFunc
	chunks chan readChunk
	rem    []byte
	eof    error
	once   sync.Once
}

func newCancelableReadCloser(ctx context.Context, r io.Reader) *cancelableReadCloser {
	readCtx, cancel := context.WithCancel(ctx)
	c := &cancelableReadCloser{
		ctx:    readCtx,
		cancel: cancel,
		chunks: make(chan readChunk),
	}
	go func() {
		defer close(c.chunks)
		buf := make([]byte, 32*1024)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case c.chunks <- readChunk{data: cp, err: err}:
				case <-readCtx.Done():
					return
				}
			} else if err != nil {
				select {
				case c.chunks <- readChunk{err: err}:
				case <-readCtx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

func (c *cancelableReadCloser) Read(p []byte) (int, error) {
	if len(c.rem) > 0 {
		n := copy(p, c.rem)
		c.rem = c.rem[n:]
		if len(c.rem) == 0 && c.eof != nil {
			err := c.eof
			c.eof = nil
			return n, err
		}
		return n, nil
	}
	if c.eof != nil {
		err := c.eof
		c.eof = nil
		return 0, err
	}
	select {
	case <-c.ctx.Done():
		return 0, c.ctx.Err()
	case chunk, ok := <-c.chunks:
		if !ok {
			if c.ctx.Err() != nil {
				return 0, c.ctx.Err()
			}
			return 0, io.EOF
		}
		if len(chunk.data) > 0 {
			n := copy(p, chunk.data)
			if n < len(chunk.data) {
				c.rem = chunk.data[n:]
				c.eof = chunk.err
				return n, nil
			}
			return n, chunk.err
		}
		return 0, chunk.err
	}
}

func (c *cancelableReadCloser) Close() error {
	c.once.Do(c.cancel)
	return nil
}

// nopWriteCloser adapts an io.Writer into an io.WriteCloser without closing
// the caller-owned underlying writer.
type nopWriteCloser struct {
	w io.Writer
}

func (n nopWriteCloser) Write(p []byte) (int, error) {
	return n.w.Write(p)
}

func (n nopWriteCloser) Close() error {
	return nil
}

// Serve validates startup configuration, constructs the MCP server, and serves
// JSON-RPC over stdin/stdout until clean client EOF or ctx cancellation.
// Before returning, Serve waits for all active tool handlers to complete their
// cleanup. Clean EOF (io.EOF or mcp.ErrConnectionClosed while ctx.Err() == nil)
// is normalized to nil.
func Serve(ctx context.Context, cfg Config, backend Backend, stdin io.Reader, stdout, stderr io.Writer) error {
	if stdin == nil {
		return fmt.Errorf("%w: stdin reader must not be nil", secerr.ErrValidation)
	}
	if stdout == nil {
		return fmt.Errorf("%w: stdout writer must not be nil", secerr.ErrValidation)
	}

	srv, err := NewServer(cfg, backend, stderr)
	if err != nil {
		return err
	}

	rc := newCancelableReadCloser(ctx, stdin)
	defer rc.Close()

	transport := &mcp.IOTransport{
		Reader: rc,
		Writer: nopWriteCloser{w: stdout},
	}
	return srv.Run(ctx, transport)
}

// Run executes the MCP server over transport, cancels any running async jobs
// and waits for all active tool handlers to finish cleanup before returning,
// and normalizes clean EOF to nil.
func (s *Server) Run(ctx context.Context, transport mcp.Transport) error {
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	s.setBaseCtx(runCtx)
	runErr := s.mcpServer.Run(runCtx, transport)

	s.jobs.beginShutdown()
	runCancel()
	s.activeHandlers.Wait()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if runErr == nil || errors.Is(runErr, io.EOF) || errors.Is(runErr, mcp.ErrConnectionClosed) {
		return nil
	}
	return runErr
}
