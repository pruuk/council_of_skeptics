//go:build unix

package safeyaml

import (
	"os"
	"syscall"
)

func openRootReadOnly(root *os.Root, relPath string) (*os.File, error) {
	return root.OpenFile(relPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
