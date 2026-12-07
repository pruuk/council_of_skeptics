package procutil

import (
	"fmt"
	"math"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// DefaultReviewerHome is the default HOME directory for dropped-privilege
// reviewer subprocesses when SKEPTICS_REVIEWER_HOME is unset.
const DefaultReviewerHome = "/home/skeptics-reviewer"

// ReviewerCredential describes the optional Unix UID/GID drop configuration
// for reviewer subprocesses inside a hardened container.
type ReviewerCredential struct {
	Enabled bool
	UID     uint32
	GID     uint32
	Home    string
}

// ReviewerCredentialFromEnv reads and validates SKEPTICS_REVIEWER_UID,
// SKEPTICS_REVIEWER_GID, and SKEPTICS_REVIEWER_HOME from the process
// environment.
func ReviewerCredentialFromEnv() (ReviewerCredential, error) {
	return LookupReviewerCredential(os.LookupEnv, platformGeteuid)
}

// LookupReviewerCredential parses and validates reviewer UID-drop settings
// using injectable environment and euid lookups so all branches are
// deterministically testable across platforms.
func LookupReviewerCredential(lookupEnv func(string) (string, bool), geteuid func() int) (ReviewerCredential, error) {
	uidStr, uidOK := lookupEnv("SKEPTICS_REVIEWER_UID")
	gidStr, gidOK := lookupEnv("SKEPTICS_REVIEWER_GID")

	if !uidOK && !gidOK {
		return ReviewerCredential{}, nil
	}
	if !uidOK || !gidOK || uidStr == "" || gidStr == "" {
		return ReviewerCredential{}, fmt.Errorf("%w: SKEPTICS_REVIEWER_UID and SKEPTICS_REVIEWER_GID must both be set and non-empty", secerr.ErrIsolation)
	}

	uid, err := parsePositiveID("SKEPTICS_REVIEWER_UID", uidStr)
	if err != nil {
		return ReviewerCredential{}, err
	}
	gid, err := parsePositiveID("SKEPTICS_REVIEWER_GID", gidStr)
	if err != nil {
		return ReviewerCredential{}, err
	}

	home := DefaultReviewerHome
	if rawHome, ok := lookupEnv("SKEPTICS_REVIEWER_HOME"); ok {
		if strings.TrimSpace(rawHome) == "" {
			return ReviewerCredential{}, fmt.Errorf("%w: SKEPTICS_REVIEWER_HOME must not be empty or whitespace", secerr.ErrIsolation)
		}
		if strings.ContainsAny(rawHome, "\x00\r\n") {
			return ReviewerCredential{}, fmt.Errorf("%w: SKEPTICS_REVIEWER_HOME contains forbidden control characters", secerr.ErrIsolation)
		}
		if !strings.HasPrefix(rawHome, "/") {
			return ReviewerCredential{}, fmt.Errorf("%w: SKEPTICS_REVIEWER_HOME must be an absolute Unix path, got %q", secerr.ErrIsolation, rawHome)
		}
		cleaned := path.Clean(rawHome)
		if cleaned == "/root" || strings.HasPrefix(cleaned, "/root/") {
			return ReviewerCredential{}, fmt.Errorf("%w: SKEPTICS_REVIEWER_HOME must not point to /root (%q)", secerr.ErrIsolation, rawHome)
		}
		home = cleaned
	}

	euid := geteuid()
	if euid < 0 {
		return ReviewerCredential{}, fmt.Errorf("%w: UID drop is only supported on Unix/Linux containers", secerr.ErrIsolation)
	}
	if euid != 0 {
		return ReviewerCredential{}, fmt.Errorf("%w: UID drop requires euid 0 (current euid=%d)", secerr.ErrIsolation, euid)
	}

	return ReviewerCredential{
		Enabled: true,
		UID:     uid,
		GID:     gid,
		Home:    home,
	}, nil
}

func parsePositiveID(name, raw string) (uint32, error) {
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 || v > math.MaxInt32 {
		return 0, fmt.Errorf("%w: %s must be a base-10 integer in [1, %d], got %q", secerr.ErrIsolation, name, math.MaxInt32, raw)
	}
	return uint32(v), nil
}
