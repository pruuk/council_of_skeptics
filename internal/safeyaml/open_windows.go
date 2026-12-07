//go:build windows

package safeyaml

import "os"

func openRootReadOnly(root *os.Root, relPath string) (*os.File, error) {
	return root.Open(relPath)
}
