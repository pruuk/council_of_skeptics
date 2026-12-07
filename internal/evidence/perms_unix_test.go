//go:build !windows

package evidence

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/procutil"
	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func TestCheckDirTraversableByCredential(t *testing.T) {
	cred := procutil.ReviewerCredential{
		Enabled: true,
		UID:     10001,
		GID:     10001,
		Home:    procutil.DefaultReviewerHome,
	}

	// 0700 owned by other UID -> ErrIsolation
	if err := checkStatTraversable(&syscall.Stat_t{Uid: 0, Gid: 0}, 0o700, "/tmp/private", cred); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("0700 other UID: got %v, want ErrIsolation", err)
	}

	// 01777 (sticky /tmp) owned by root -> ok
	if err := checkStatTraversable(&syscall.Stat_t{Uid: 0, Gid: 0}, os.ModeSticky|0o777, "/tmp", cred); err != nil {
		t.Fatalf("01777 root: unexpected error: %v", err)
	}

	// 0710 owned by root:10001 -> ok (group execute)
	if err := checkStatTraversable(&syscall.Stat_t{Uid: 0, Gid: 10001}, 0o710, "/tmp/grp", cred); err != nil {
		t.Fatalf("0710 matching GID: unexpected error: %v", err)
	}

	// 0700 owned by 10001:0 -> ok (owner execute)
	if err := checkStatTraversable(&syscall.Stat_t{Uid: 10001, Gid: 0}, 0o700, "/tmp/own", cred); err != nil {
		t.Fatalf("0700 matching UID: unexpected error: %v", err)
	}

	// Real filesystem check on temp dir.
	otherCred := procutil.ReviewerCredential{
		Enabled: true,
		UID:     uint32(os.Getuid()) + 1,
		GID:     uint32(os.Getgid()) + 1,
		Home:    procutil.DefaultReviewerHome,
	}
	privateDir := t.TempDir()
	if err := os.Chmod(privateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifyDirTraversable(privateDir, otherCred); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("verifyDirTraversable(0700 other UID): got %v, want ErrIsolation", err)
	}

	publicDir := t.TempDir()
	if err := os.Chmod(publicDir, fs.FileMode(0o755)); err != nil {
		t.Fatal(err)
	}
	if err := verifyDirTraversable(publicDir, otherCred); err != nil {
		t.Fatalf("verifyDirTraversable(0755): unexpected error: %v", err)
	}
}
