package review

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

type diagEvent struct {
	Stage    string
	Charter  string
	Provider string
	Model    string
	Duration time.Duration
	Status   string
	Err      error
	Excerpt  string
	Note     string
}

// diagLogger writes mutex-synchronized structured diagnostic lines to stderr.
type diagLogger struct {
	mu sync.Mutex
	w  io.Writer
}

func newDiagLogger(w io.Writer) *diagLogger {
	if w == nil {
		w = io.Discard
	}
	return &diagLogger{w: w}
}

func (d *diagLogger) log(ev diagEvent) {
	if d == nil || d.w == nil {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[skeptics] stage=%s", ev.Stage)
	if ev.Charter != "" {
		fmt.Fprintf(&b, " charter=%s", ev.Charter)
	}
	if ev.Provider != "" {
		fmt.Fprintf(&b, " provider=%s", ev.Provider)
	}
	if ev.Model != "" {
		fmt.Fprintf(&b, " model=%q", ev.Model)
	}
	if ev.Duration > 0 {
		fmt.Fprintf(&b, " duration_ms=%d", ev.Duration.Milliseconds())
	}
	if ev.Status != "" {
		fmt.Fprintf(&b, " status=%s", ev.Status)
	}
	if ev.Note != "" {
		fmt.Fprintf(&b, " note=%q", ev.Note)
	}
	if ev.Err != nil {
		fmt.Fprintf(&b, " error=%q", ev.Err.Error())
	}
	if ev.Excerpt != "" {
		excerpt := TruncateUTF8(ev.Excerpt, ExcerptMaxBytes)
		fmt.Fprintf(&b, " excerpt=%q", excerpt)
	}
	b.WriteByte('\n')

	d.mu.Lock()
	_, _ = io.WriteString(d.w, b.String())
	d.mu.Unlock()
}

func (d *diagLogger) logWarning(stage, msg string) {
	d.log(diagEvent{
		Stage:  stage,
		Status: "warning",
		Note:   msg,
	})
}
