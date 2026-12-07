//go:build unix

package procutil

import "os"

func platformGeteuid() int {
	return os.Geteuid()
}
