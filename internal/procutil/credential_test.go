package procutil

import (
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

func mapLookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestLookupReviewerCredential_Disabled(t *testing.T) {
	// Neither UID nor GID set -> disabled even on Windows (-1) or non-root Unix (10000).
	for _, euid := range []int{0, 10000, -1} {
		cred, err := LookupReviewerCredential(mapLookup(map[string]string{}), func() int { return euid })
		if err != nil {
			t.Fatalf("euid=%d: unexpected error: %v", euid, err)
		}
		if cred.Enabled {
			t.Fatalf("euid=%d: expected Enabled=false, got %+v", euid, cred)
		}
	}
}

func TestLookupReviewerCredential_Valid(t *testing.T) {
	t.Run("default_home", func(t *testing.T) {
		cred, err := LookupReviewerCredential(mapLookup(map[string]string{
			"SKEPTICS_REVIEWER_UID": "10001",
			"SKEPTICS_REVIEWER_GID": "10001",
		}), func() int { return 0 })
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !cred.Enabled || cred.UID != 10001 || cred.GID != 10001 || cred.Home != DefaultReviewerHome {
			t.Fatalf("unexpected cred: %+v", cred)
		}
		if DefaultReviewerHome != "/home/skeptics-reviewer" {
			t.Fatalf("DefaultReviewerHome = %q, want /home/skeptics-reviewer", DefaultReviewerHome)
		}
	})

	t.Run("custom_home", func(t *testing.T) {
		cred, err := LookupReviewerCredential(mapLookup(map[string]string{
			"SKEPTICS_REVIEWER_UID":  "10001",
			"SKEPTICS_REVIEWER_GID":  "10002",
			"SKEPTICS_REVIEWER_HOME": "/home/custom-reviewer",
		}), func() int { return 0 })
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !cred.Enabled || cred.UID != 10001 || cred.GID != 10002 || cred.Home != "/home/custom-reviewer" {
			t.Fatalf("unexpected cred: %+v", cred)
		}
	})

	t.Run("max_int32_allowed", func(t *testing.T) {
		maxStr := strconv.FormatInt(math.MaxInt32, 10)
		cred, err := LookupReviewerCredential(mapLookup(map[string]string{
			"SKEPTICS_REVIEWER_UID": maxStr,
			"SKEPTICS_REVIEWER_GID": maxStr,
		}), func() int { return 0 })
		if err != nil {
			t.Fatalf("unexpected error for MaxInt32: %v", err)
		}
		if !cred.Enabled || cred.UID != math.MaxInt32 || cred.GID != math.MaxInt32 {
			t.Fatalf("unexpected cred: %+v", cred)
		}
	})
}

func TestLookupReviewerCredential_FailClosed(t *testing.T) {
	maxInt32Plus1 := strconv.FormatInt(int64(math.MaxInt32)+1, 10)
	maxUint32 := strconv.FormatUint(uint64(math.MaxUint32), 10) // 4294967295 / 0xFFFFFFFF

	cases := []struct {
		name string
		env  map[string]string
		euid int
	}{
		{
			name: "partial_uid_only",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001"},
			euid: 0,
		},
		{
			name: "partial_gid_only",
			env:  map[string]string{"SKEPTICS_REVIEWER_GID": "10001"},
			euid: 0,
		},
		{
			name: "partial_uid_empty",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "", "SKEPTICS_REVIEWER_GID": "10001"},
			euid: 0,
		},
		{
			name: "partial_gid_empty",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": ""},
			euid: 0,
		},
		{
			name: "both_empty_set",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "", "SKEPTICS_REVIEWER_GID": ""},
			euid: 0,
		},
		{
			name: "uid_zero",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "0", "SKEPTICS_REVIEWER_GID": "10001"},
			euid: 0,
		},
		{
			name: "gid_zero",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "0"},
			euid: 0,
		},
		{
			name: "uid_negative",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "-1", "SKEPTICS_REVIEWER_GID": "10001"},
			euid: 0,
		},
		{
			name: "gid_negative",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "-5"},
			euid: 0,
		},
		{
			name: "uid_max_uint32_0xffffffff",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": maxUint32, "SKEPTICS_REVIEWER_GID": "10001"},
			euid: 0,
		},
		{
			name: "gid_max_uint32_0xffffffff",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": maxUint32},
			euid: 0,
		},
		{
			name: "uid_max_int32_plus_1",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": maxInt32Plus1, "SKEPTICS_REVIEWER_GID": "10001"},
			euid: 0,
		},
		{
			name: "gid_max_int32_plus_1",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": maxInt32Plus1},
			euid: 0,
		},
		{
			name: "uid_non_numeric",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "abc", "SKEPTICS_REVIEWER_GID": "10001"},
			euid: 0,
		},
		{
			name: "gid_non_numeric",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001x"},
			euid: 0,
		},
		{
			name: "home_explicit_empty",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": ""},
			euid: 0,
		},
		{
			name: "home_whitespace",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": "   "},
			euid: 0,
		},
		{
			name: "home_nul_byte",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": "/home/rev\x00x"},
			euid: 0,
		},
		{
			name: "home_cr_byte",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": "/home/rev\rx"},
			euid: 0,
		},
		{
			name: "home_lf_byte",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": "/home/rev\nx"},
			euid: 0,
		},
		{
			name: "home_relative",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": "home/reviewer"},
			euid: 0,
		},
		{
			name: "home_root_exact",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": "/root"},
			euid: 0,
		},
		{
			name: "home_root_trailing_slash",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": "/root/"},
			euid: 0,
		},
		{
			name: "home_root_subpath",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": "/root/sub"},
			euid: 0,
		},
		{
			name: "home_root_via_dotdot",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001", "SKEPTICS_REVIEWER_HOME": "/home/../root"},
			euid: 0,
		},
		{
			name: "non_root_unix_euid",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001"},
			euid: 10000,
		},
		{
			name: "windows_non_unix_euid",
			env:  map[string]string{"SKEPTICS_REVIEWER_UID": "10001", "SKEPTICS_REVIEWER_GID": "10001"},
			euid: -1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cred, err := LookupReviewerCredential(mapLookup(tc.env), func() int { return tc.euid })
			if !errors.Is(err, secerr.ErrIsolation) {
				t.Fatalf("case %s: got (%+v, %v), want secerr.ErrIsolation", tc.name, cred, err)
			}
		})
	}
}

func TestReviewerCredentialFromEnv(t *testing.T) {
	t.Setenv("SKEPTICS_REVIEWER_UID", "invalid")
	t.Setenv("SKEPTICS_REVIEWER_GID", "10001")
	if _, err := ReviewerCredentialFromEnv(); !errors.Is(err, secerr.ErrIsolation) {
		t.Fatalf("expected ErrIsolation for invalid SKEPTICS_REVIEWER_UID, got: %v", err)
	}
}
