package provider

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestParseCmdShim_NativeExe(t *testing.T) {
	shim := `@ECHO off
GOTO start
:find_dp0
SET dp0=%~dp0
EXIT /b
:start
SETLOCAL
CALL :find_dp0
"%dp0%\node_modules\@anthropic-ai\claude-code\bin\claude.exe"   %*
`
	shimDir := filepath.Join("C:", "Users", "Test User", "AppData", "Roaming", "npm")
	wantExe := filepath.Join(shimDir, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")

	resolved, err := parseCmdShim(
		shimDir,
		shim,
		func(p string) bool { return p == wantExe },
		func(name string) (string, error) { return "", errors.New("should not call lookPath for native exe") },
	)
	if err != nil {
		t.Fatalf("parseCmdShim(native exe) failed: %v", err)
	}
	if resolved.Path != wantExe {
		t.Fatalf("Path = %q, want %q", resolved.Path, wantExe)
	}
	if len(resolved.PrefixArgs) != 0 {
		t.Fatalf("expected no PrefixArgs, got %v", resolved.PrefixArgs)
	}
}

func TestParseCmdShim_NodeJSFallback(t *testing.T) {
	shim := `@ECHO off
GOTO start
:find_dp0
SET dp0=%~dp0
EXIT /b
:start
SETLOCAL
CALL :find_dp0
IF EXIST "%dp0%\node.exe" (
  SET "_prog=%dp0%\node.exe"
) ELSE (
  SET "_prog=node"
)
endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & "%_prog%"  "%dp0%\node_modules\@anthropic-ai\claude-code\cli.js" %*
`
	shimDir := filepath.Join("opt", "npm")
	wantJS := filepath.Join(shimDir, "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	wantNode := filepath.Join("usr", "bin", "node")

	resolved, err := parseCmdShim(
		shimDir,
		shim,
		func(p string) bool { return p == wantJS },
		func(name string) (string, error) {
			if name == "node" {
				return wantNode, nil
			}
			return "", errors.New("not found")
		},
	)
	if err != nil {
		t.Fatalf("parseCmdShim(node+js) failed: %v", err)
	}
	if resolved.Path != wantNode {
		t.Fatalf("Path = %q, want %q", resolved.Path, wantNode)
	}
	if len(resolved.PrefixArgs) != 1 || resolved.PrefixArgs[0] != wantJS {
		t.Fatalf("PrefixArgs = %v, want [%q]", resolved.PrefixArgs, wantJS)
	}
}

func TestParseCmdShim_UnknownFailsClosed(t *testing.T) {
	shim := `@ECHO off
powershell -Command "echo pwned"
`
	_, err := parseCmdShim(
		"C:\\npm",
		shim,
		func(string) bool { return false },
		func(string) (string, error) { return "", errors.New("not found") },
	)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable for unrecognized .cmd shim, got: %v", err)
	}
	if IsRetryable(err) {
		t.Fatalf("expected unrecognized .cmd shim to be non-retryable, got true: %v", err)
	}
}
