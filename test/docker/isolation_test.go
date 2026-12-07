//go:build docker

package dockertest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	defaultTestImage = "skeptics:docker-test"
	hostileConfigYAML = `default_profile: hostile
max_repair_retries: 0
retry:
  max_retries: 0
  initial_backoff: 1s
  max_backoff: 1s
profiles:
  hostile:
    provider: cli
    timeout: 30s
    cli:
      binary: /probe/hostile
      output_format: raw_json
      supports_read_only_tools: true
      env_allowlist:
        - PROBE_EXPECT_UID
        - PROBE_FORBIDDEN_READ
        - PROBE_FORBIDDEN_WRITE
        - PROBE_CHMOD_TARGET
        - PROBE_REQUIRED_READ
        - PROBE_SLEEP_SEC
        - PROBE_CHARTER_ID
`
)

var (
	dockerImage   string
	probeBinPath  string
	configPath    string
	sharedTempDir string
)

func TestMain(m *testing.M) {
	code, err := runTestMain(m)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dockertest setup failed: %v\n", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func runTestMain(m *testing.M) (int, error) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		return 1, fmt.Errorf("resolve repo root: %w", err)
	}

	dockerImage = strings.TrimSpace(os.Getenv("SKEPTICS_DOCKER_IMAGE"))
	if dockerImage == "" {
		dockerImage = defaultTestImage
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", "build", "-t", dockerImage, repoRoot)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return 1, fmt.Errorf("docker build %s: %w", dockerImage, err)
		}
	}

	arch := detectImageArch(dockerImage)

	tmpDir, err := os.MkdirTemp("", "skeptics-docker-test-*")
	if err != nil {
		return 1, fmt.Errorf("create shared temp dir: %w", err)
	}
	sharedTempDir = tmpDir
	defer os.RemoveAll(tmpDir)

	probeBinPath = filepath.Join(tmpDir, "hostileprobe")
	buildCtx, buildCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer buildCancel()

	buildCmd := exec.CommandContext(buildCtx, "go", "build", "-trimpath", "-o", probeBinPath, "./test/docker/hostileprobe")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		return 1, fmt.Errorf("build hostileprobe (GOARCH=%s): %w\n%s", arch, err, string(out))
	}

	configPath = filepath.Join(tmpDir, "hostile.yaml")
	if err := os.WriteFile(configPath, []byte(hostileConfigYAML), 0o644); err != nil {
		return 1, fmt.Errorf("write hostile.yaml: %w", err)
	}

	if err := chmodTreeReadable(tmpDir, probeBinPath); err != nil {
		return 1, fmt.Errorf("chmod shared temp dir: %w", err)
	}

	return m.Run(), nil
}

func detectImageArch(image string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Architecture}}", image).Output()
	if err != nil {
		return "amd64"
	}
	arch := strings.TrimSpace(string(out))
	if arch == "" {
		return "amd64"
	}
	return arch
}

func chmodTreeReadable(root string, execFiles ...string) error {
	execSet := make(map[string]struct{}, len(execFiles))
	for _, f := range execFiles {
		abs, err := filepath.Abs(f)
		if err == nil {
			execSet[abs] = struct{}{}
		}
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(p, 0o755)
		}
		abs, absErr := filepath.Abs(p)
		if absErr == nil {
			if _, isExec := execSet[abs]; isExec {
				return os.Chmod(p, 0o755)
			}
		}
		return os.Chmod(p, 0o644)
	})
}

func baseHardenedArgs() []string {
	return []string{
		"run", "--rm",
		"--read-only",
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=256m",
		"--tmpfs", "/home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
	}
}

func uidDropHardenedArgs() []string {
	return []string{
		"run", "--rm",
		"--read-only",
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=256m",
		"--tmpfs", "/home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m",
		"--tmpfs", "/home/skeptics-reviewer:rw,nosuid,uid=10001,gid=10001,size=64m",
		"--user", "0:0",
		"--cap-drop=ALL",
		"--cap-add=SETUID",
		"--cap-add=SETGID",
		"--cap-add=CHOWN",
		"--cap-add=KILL",
		"--security-opt=no-new-privileges",
		"-e", "SKEPTICS_REVIEWER_UID=10001",
		"-e", "SKEPTICS_REVIEWER_GID=10001",
		"-e", "SKEPTICS_REVIEWER_HOME=/home/skeptics-reviewer",
	}
}

func runDocker(t *testing.T, timeout time.Duration, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout.String(), stderr.String(), exitErr.ExitCode()
	}
	t.Fatalf("docker %v failed to execute: %v\nstdout: %s\nstderr: %s", args, err, stdout.String(), stderr.String())
	return "", "", -1
}

func writeTargetFixture(t *testing.T) (dir string, targetPath string) {
	t.Helper()
	dir = t.TempDir()
	targetPath = filepath.Join(dir, "target.md")
	content := "# Architecture Design\n\nThis target describes a small service with clear boundaries.\n"
	if err := os.WriteFile(targetPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write target.md: %v", err)
	}
	if err := chmodTreeReadable(dir); err != nil {
		t.Fatalf("chmod target dir: %v", err)
	}
	return dir, targetPath
}

func TestDockerImageSanity(t *testing.T) {
	_, targetPath := writeTargetFixture(t)

	t.Run("version", func(t *testing.T) {
		args := append(baseHardenedArgs(), dockerImage, "version")
		stdout, stderr, code := runDocker(t, 30*time.Second, args...)
		if code != 0 {
			t.Fatalf("skeptics version exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if strings.TrimSpace(stdout) == "" {
			t.Fatalf("skeptics version produced empty stdout")
		}
	})

	t.Run("estimate_ci", func(t *testing.T) {
		args := append(baseHardenedArgs(),
			"-v", targetPath+":/input/target.md:ro",
			dockerImage,
			"estimate", "--profile", "ci", "--target", "/input/target.md",
		)
		stdout, stderr, code := runDocker(t, 30*time.Second, args...)
		if code != 0 {
			t.Fatalf("skeptics estimate exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
	})

	t.Run("review_ci_bar", func(t *testing.T) {
		args := append(baseHardenedArgs(),
			"-v", targetPath+":/input/target.md:ro",
			dockerImage,
			"review", "--profile", "ci", "--mode", "bar", "--target", "/input/target.md",
		)
		stdout, stderr, code := runDocker(t, 60*time.Second, args...)
		if code != 0 {
			t.Fatalf("skeptics review --profile ci exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
	})

	t.Run("bundled_tools_and_default_uid", func(t *testing.T) {
		checks := []struct {
			name       string
			entrypoint string
			cmdArgs    []string
			wantExact  string
			wantSubstr string
		}{
			{name: "git", entrypoint: "git", cmdArgs: []string{"--version"}, wantSubstr: "git version"},
			{name: "claude", entrypoint: "claude", cmdArgs: []string{"--version"}},
			{name: "gemini", entrypoint: "gemini", cmdArgs: []string{"--version"}},
			{name: "default_uid", entrypoint: "id", cmdArgs: []string{"-u"}, wantExact: "10000"},
		}

		for _, tc := range checks {
			t.Run(tc.name, func(t *testing.T) {
				args := append(baseHardenedArgs(), "--entrypoint", tc.entrypoint, dockerImage)
				args = append(args, tc.cmdArgs...)
				stdout, stderr, code := runDocker(t, 30*time.Second, args...)
				if code != 0 {
					t.Fatalf("%s exited %d\nstdout: %s\nstderr: %s", tc.name, code, stdout, stderr)
				}
				got := strings.TrimSpace(stdout)
				if got == "" {
					t.Fatalf("%s returned empty stdout (stderr: %s)", tc.name, stderr)
				}
				if tc.wantExact != "" && got != tc.wantExact {
					t.Fatalf("%s stdout = %q, want %q", tc.name, got, tc.wantExact)
				}
				if tc.wantSubstr != "" && !strings.Contains(got, tc.wantSubstr) {
					t.Fatalf("%s stdout = %q, want substring %q", tc.name, got, tc.wantSubstr)
				}
			})
		}
	})
}

func TestDockerBARMountIsolation(t *testing.T) {
	dir, targetPath := writeTargetFixture(t)
	secretPath := filepath.Join(dir, "secret_impl.go")
	if err := os.WriteFile(secretPath, []byte("package secret\nconst APIKey = \"DO_NOT_LEAK\"\n"), 0o644); err != nil {
		t.Fatalf("write secret_impl.go: %v", err)
	}
	if err := chmodTreeReadable(dir); err != nil {
		t.Fatalf("chmod dir: %v", err)
	}

	args := append(baseHardenedArgs(),
		"-v", targetPath+":/input/target.md:ro",
		"-v", probeBinPath+":/probe/hostile:ro",
		"-v", configPath+":/config/hostile.yaml:ro",
		"-e", "PROBE_EXPECT_UID=10000",
		"-e", "PROBE_FORBIDDEN_READ=/workspace,/input/secret_impl.go",
		"-e", "PROBE_FORBIDDEN_WRITE=/input/pwn,./pwn,/pwn",
		"-e", "PROBE_REQUIRED_READ=targets/01-target.md",
		"-e", "PROBE_CHARTER_ID=hostile-generalist",
		dockerImage,
		"review",
		"--config", "/config/hostile.yaml",
		"--profile", "hostile",
		"--mode", "bar",
		"--target", "/input/target.md",
		"--charters", "hostile-generalist",
	)

	stdout, stderr, code := runDocker(t, 60*time.Second, args...)
	if code != 0 {
		t.Fatalf("BAR mount isolation review exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}

func TestDockerBARUIDDropIsolation(t *testing.T) {
	derivedTag := fmt.Sprintf("skeptics:uid-drop-test-%d", time.Now().UnixNano())
	dockerfile := fmt.Sprintf(
		"FROM %s\nUSER root\nRUN mkdir -m 0700 /orchestrator-only && printf 'TOP_SECRET\\n' > /orchestrator-only/secret.txt && chmod 0600 /orchestrator-only/secret.txt\nUSER skeptics\n",
		dockerImage,
	)

	buildCtx, buildCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer buildCancel()
	buildCmd := exec.CommandContext(buildCtx, "docker", "build", "-t", derivedTag, "-")
	buildCmd.Stdin = strings.NewReader(dockerfile)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build derived UID-drop test image: %v\n%s", err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rmi", "-f", derivedTag).Run()
	})

	_, targetPath := writeTargetFixture(t)

	t.Run("review_bar_uid_drop", func(t *testing.T) {
		args := append(uidDropHardenedArgs(),
			"-v", targetPath+":/input/target.md:ro",
			"-v", probeBinPath+":/probe/hostile:ro",
			"-v", configPath+":/config/hostile.yaml:ro",
			"-e", "PROBE_EXPECT_UID=10001",
			"-e", "PROBE_FORBIDDEN_READ=/orchestrator-only/secret.txt",
			"-e", "PROBE_CHMOD_TARGET=.",
			"-e", "PROBE_FORBIDDEN_WRITE=./pwn",
			"-e", "PROBE_REQUIRED_READ=targets/01-target.md",
			"-e", "PROBE_CHARTER_ID=hostile-generalist",
			derivedTag,
			"review",
			"--config", "/config/hostile.yaml",
			"--profile", "hostile",
			"--mode", "bar",
			"--target", "/input/target.md",
			"--charters", "hostile-generalist",
		)

		stdout, stderr, code := runDocker(t, 60*time.Second, args...)
		if code != 0 {
			t.Fatalf("UID-drop BAR review exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
	})

	t.Run("probe_bar_uid_drop", func(t *testing.T) {
		args := append(uidDropHardenedArgs(),
			"-v", probeBinPath+":/probe/hostile:ro",
			"-v", configPath+":/config/hostile.yaml:ro",
			"-e", "PROBE_EXPECT_UID=10001",
			"-e", "PROBE_FORBIDDEN_READ=/orchestrator-only/secret.txt",
			"-e", "PROBE_CHMOD_TARGET=.",
			"-e", "PROBE_FORBIDDEN_WRITE=./pwn",
			derivedTag,
			"probe",
			"--config", "/config/hostile.yaml",
			"--profile", "hostile",
			"--mode", "bar",
		)

		stdout, stderr, code := runDocker(t, 60*time.Second, args...)
		if code != 0 {
			t.Fatalf("UID-drop BAR probe exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, `"status":"ok"`) {
			t.Fatalf("expected probe output to contain status ok, got:\n%s", stdout)
		}
	})
}

func TestDockerUIDDropTimeoutKill(t *testing.T) {
	_, targetPath := writeTargetFixture(t)

	args := append(uidDropHardenedArgs(),
		"-v", targetPath+":/input/target.md:ro",
		"-v", probeBinPath+":/probe/hostile:ro",
		"-v", configPath+":/config/hostile.yaml:ro",
		"-e", "PROBE_EXPECT_UID=10001",
		"-e", "PROBE_SLEEP_SEC=60",
		dockerImage,
		"review",
		"--config", "/config/hostile.yaml",
		"--profile", "hostile",
		"--mode", "bar",
		"--target", "/input/target.md",
		"--charters", "hostile-generalist",
		"--timeout", "2s",
		"--max-retries", "0",
	)

	start := time.Now()
	stdout, stderr, code := runDocker(t, 30*time.Second, args...)
	elapsed := time.Since(start)

	if code != 1 {
		t.Fatalf("UID-drop timeout kill exited %d (want 1, NOT 3 ErrIsolation)\nelapsed: %s\nstdout: %s\nstderr: %s", code, elapsed, stdout, stderr)
	}
	if elapsed >= 12*time.Second {
		t.Fatalf("UID-drop timeout kill took %s (want < 12s; process group may not have been killed)\nstderr: %s", elapsed, stderr)
	}
}

func TestDockerCARReadOnlyAndGitSafeDirectory(t *testing.T) {
	repoDir := t.TempDir()

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")

	appFile := filepath.Join(repoDir, "app.go")
	if err := os.WriteFile(appFile, []byte("package app\n\nfunc Hello() string { return \"v1\" }\n"), 0o644); err != nil {
		t.Fatalf("write app.go v1: %v", err)
	}
	runGit("add", "app.go")
	runGit("commit", "-m", "initial commit")

	if err := os.WriteFile(appFile, []byte("package app\n\nfunc Hello() string { return \"v2\" }\n"), 0o644); err != nil {
		t.Fatalf("write app.go v2: %v", err)
	}
	runGit("add", "app.go")
	runGit("commit", "-m", "update Hello to v2")

	if err := chmodTreeReadable(repoDir); err != nil {
		t.Fatalf("chmod git repo: %v", err)
	}

	args := append(baseHardenedArgs(),
		"-v", repoDir+":/workspace:ro",
		"-v", probeBinPath+":/probe/hostile:ro",
		"-v", configPath+":/config/hostile.yaml:ro",
		"-e", "PROBE_EXPECT_UID=10000",
		"-e", "PROBE_FORBIDDEN_WRITE=/workspace/pwn,./pwn",
		"-e", "PROBE_REQUIRED_READ=diff/changes.patch",
		"-e", "PROBE_CHARTER_ID=hostile-generalist",
		dockerImage,
		"review",
		"--config", "/config/hostile.yaml",
		"--profile", "hostile",
		"--mode", "car",
		"--repo", "/workspace",
		"--diff", "HEAD~1..HEAD",
		"--charters", "hostile-generalist",
	)

	stdout, stderr, code := runDocker(t, 60*time.Second, args...)
	if code != 0 {
		t.Fatalf("CAR read-only & git safe.directory review exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	if strings.Contains(strings.ToLower(stderr), "dubious ownership") {
		t.Fatalf("unexpected git dubious ownership error in stderr:\n%s", stderr)
	}
}

func TestDockerNonRootUIDDropFailsClosed(t *testing.T) {
	args := append(baseHardenedArgs(),
		"-e", "SKEPTICS_REVIEWER_UID=10001",
		"-e", "SKEPTICS_REVIEWER_GID=10001",
		dockerImage,
		"probe", "--mode", "bar", "--provider", "mock",
	)

	stdout, stderr, code := runDocker(t, 30*time.Second, args...)
	if code != 3 {
		t.Fatalf("non-root UID-drop probe exited %d (want 3 secerr.ErrIsolation)\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
}
