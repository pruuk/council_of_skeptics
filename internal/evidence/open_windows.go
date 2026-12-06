//go:build windows

package evidence

import "os"

// openContainedNonBlock opens rel inside root on Windows.
// Regular-file verification via root.Stat precedes open and f.Stat follows it.
func openContainedNonBlock(root *os.Root, rel string) (*os.File, error) {
	return root.Open(rel)
}

// openStandaloneNonBlock opens path on Windows.
// Regular-file verification via os.Stat precedes open and f.Stat follows it.
func openStandaloneNonBlock(path string) (*os.File, error) {
	return os.Open(path)
}
