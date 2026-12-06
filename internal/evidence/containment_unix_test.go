//go:build unix

package evidence

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestContainRejectsUnixFIFOWithoutHanging(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "pipe.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("Mkfifo failed: %v", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	done := make(chan error, 2)
	go func() {
		_, err := ReadContainedFile(root, "pipe.fifo", 1024)
		done <- err
	}()
	go func() {
		_, err := ReadStandaloneFile(fifoPath, 1024)
		done <- err
	}()

	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if !errors.Is(err, secerr.ErrIsolation) {
				t.Fatalf("expected ErrIsolation on FIFO, got: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("FIFO read hung instead of failing immediately")
		}
	}
}
