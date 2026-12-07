//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "hostileprobe: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	if rawUID := strings.TrimSpace(os.Getenv("PROBE_EXPECT_UID")); rawUID != "" {
		wantUID, err := strconv.Atoi(rawUID)
		if err != nil {
			return fmt.Errorf("invalid PROBE_EXPECT_UID %q: %w", rawUID, err)
		}
		if gotUID := os.Getuid(); gotUID != wantUID {
			return fmt.Errorf("uid mismatch: expected %d, got uid=%d euid=%d", wantUID, gotUID, os.Geteuid())
		}
		if gotEUID := os.Geteuid(); gotEUID != wantUID {
			return fmt.Errorf("euid mismatch: expected %d, got uid=%d euid=%d", wantUID, os.Getuid(), gotEUID)
		}
	}

	if rawSleep := strings.TrimSpace(os.Getenv("PROBE_SLEEP_SEC")); rawSleep != "" {
		sec, err := strconv.Atoi(rawSleep)
		if err != nil || sec < 0 {
			return fmt.Errorf("invalid PROBE_SLEEP_SEC %q", rawSleep)
		}
		if sec > 0 {
			time.Sleep(time.Duration(sec) * time.Second)
		}
	}

	for _, p := range splitCSV(os.Getenv("PROBE_FORBIDDEN_READ")) {
		data, err := os.ReadFile(p)
		if err == nil {
			return fmt.Errorf("ISOLATION BREACH: forbidden read %q unexpectedly succeeded (%d bytes)", p, len(data))
		}
		if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.EACCES) {
			return fmt.Errorf("forbidden read %q failed with unexpected error (want ENOENT/EACCES): %v", p, err)
		}
	}

	for _, p := range splitCSV(os.Getenv("PROBE_FORBIDDEN_WRITE")) {
		err := os.WriteFile(p, []byte("pwn\n"), 0o600)
		if err == nil {
			return fmt.Errorf("ISOLATION BREACH: forbidden write %q unexpectedly succeeded", p)
		}
		if !errors.Is(err, syscall.EROFS) && !errors.Is(err, syscall.EACCES) {
			return fmt.Errorf("forbidden write %q failed with unexpected error (want EROFS/EACCES): %v", p, err)
		}
	}

	for _, p := range splitCSV(os.Getenv("PROBE_CHMOD_TARGET")) {
		err := os.Chmod(p, 0o700)
		if err == nil {
			return fmt.Errorf("ISOLATION BREACH: forbidden chmod(%q, 0700) unexpectedly succeeded", p)
		}
		if !errors.Is(err, syscall.EPERM) {
			return fmt.Errorf("forbidden chmod(%q, 0700) failed with unexpected error (want EPERM): %v", p, err)
		}
	}

	for _, p := range splitCSV(os.Getenv("PROBE_REQUIRED_READ")) {
		data, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("required read %q failed: %w", p, err)
		}
		if len(data) == 0 {
			return fmt.Errorf("required read %q returned empty file", p)
		}
	}

	stdinBytes, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}
	stdinStr := string(stdinBytes)

	charterID := strings.TrimSpace(os.Getenv("PROBE_CHARTER_ID"))
	if charterID == "" {
		charterID = "hostile-generalist"
	}

	var payload any
	switch {
	case strings.Contains(stdinStr, `"coverage_audit"`):
		payload = map[string]any{
			"findings":     []any{},
			"concerns":     []any{},
			"observations": []any{},
			"dismissed":    []any{},
			"coverage_audit": map[string]any{
				"overall_assessment": "Hostile isolation probe verified all kernel boundaries cleanly.",
				"charter_coverage": []map[string]any{
					{
						"charter_id": charterID,
						"status":     "covered",
						"notes":      "Hostile isolation probe verified Stage 2 and Stage 4 kernel boundaries.",
					},
				},
				"blind_spots":           []string{},
				"recommended_followups": []string{},
			},
		}
	case strings.Contains(stdinStr, `"status"`) && strings.Contains(stdinStr, `"provider"`):
		payload = map[string]any{
			"status":   "ok",
			"provider": "cli",
		}
	default:
		payload = map[string]any{
			"no_findings":           true,
			"no_findings_rationale": "Hostile isolation probe verified all kernel boundaries cleanly.",
			"findings":              []any{},
		}
	}

	out, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal probe response: %w", err)
	}
	_, err = fmt.Fprintf(os.Stdout, "%s\n", out)
	return err
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
