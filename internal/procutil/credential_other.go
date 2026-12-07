//go:build !unix

package procutil

func platformGeteuid() int {
	return -1
}
