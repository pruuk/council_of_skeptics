//go:build unix

package evidence

import (
	"os"
	"syscall"
)

// openContainedNonBlock opens rel inside root with O_NONBLOCK so a TOCTOU swap
// to a FIFO or blocking device cannot hang the process.
func openContainedNonBlock(root *os.Root, rel string) (*os.File, error) {
	return root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// openStandaloneNonBlock opens path with O_NONBLOCK so a TOCTOU swap to a FIFO
// or blocking device cannot hang the process.
func openStandaloneNonBlock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
