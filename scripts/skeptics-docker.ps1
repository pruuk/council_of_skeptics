#!/usr/bin/env pwsh
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$Image = if ($env:SKEPTICS_DOCKER_IMAGE) { $env:SKEPTICS_DOCKER_IMAGE } else { 'skeptics:local' }

function Fail([string]$Message) {
    [Console]::Error.WriteLine("skeptics-docker: error: $Message")
    exit 1
}

function Resolve-AbsPath([string]$PathValue) {
    if ([System.IO.Path]::IsPathRooted($PathValue)) {
        return [System.IO.Path]::GetFullPath($PathValue)
    }
    return [System.IO.Path]::GetFullPath((Join-Path (Get-Location).Path $PathValue))
}

function Test-InsideDir([string]$Candidate, [string]$Root) {
    $c = $Candidate.TrimEnd('\', '/')
    $r = $Root.TrimEnd('\', '/')
    if ($c.Equals($r, [System.StringComparison]::OrdinalIgnoreCase)) {
        return $true
    }
    return $c.StartsWith($r + [System.IO.Path]::DirectorySeparatorChar, [System.StringComparison]::OrdinalIgnoreCase)
}

function Require-Val([string]$Flag, [int]$Index, [int]$Total) {
    if (($Index + 1) -ge $Total) {
        Fail "missing value for $Flag"
    }
}

$UidDrop = $false
$ClaudeAuthHost = $null
$GeminiAuthHost = $null
$OutDirHost = $null

$Mode = ''
$RepoHost = $null
$HasDiff = $false
$OutRaw = $null
$JsonOutRaw = $null

$TargetIdx = 0
$RulesIdx = 0

$DockerMounts = [System.Collections.Generic.List[string]]::new()
$SkepticsArgs = [System.Collections.Generic.List[string]]::new()

$RawArgs = @($args)
$i = 0
while ($i -lt $RawArgs.Count) {
    $arg = [string]$RawArgs[$i]
    switch -Wildcard ($arg) {
        '--uid-drop' {
            $UidDrop = $true
            $i++
        }
        '--claude-auth' {
            Require-Val $arg $i $RawArgs.Count
            $ClaudeAuthHost = [string]$RawArgs[$i + 1]
            $i += 2
        }
        '--claude-auth=*' {
            $ClaudeAuthHost = $arg.Substring('--claude-auth='.Length)
            $i++
        }
        '--gemini-auth' {
            Require-Val $arg $i $RawArgs.Count
            $GeminiAuthHost = [string]$RawArgs[$i + 1]
            $i += 2
        }
        '--gemini-auth=*' {
            $GeminiAuthHost = $arg.Substring('--gemini-auth='.Length)
            $i++
        }
        '--out-dir' {
            Require-Val $arg $i $RawArgs.Count
            $OutDirHost = [string]$RawArgs[$i + 1]
            $i += 2
        }
        '--out-dir=*' {
            $OutDirHost = $arg.Substring('--out-dir='.Length)
            $i++
        }
        '--mode' {
            Require-Val $arg $i $RawArgs.Count
            $val = [string]$RawArgs[$i + 1]
            $Mode = $val.ToLowerInvariant()
            $SkepticsArgs.Add('--mode')
            $SkepticsArgs.Add($val)
            $i += 2
        }
        '--mode=*' {
            $val = $arg.Substring('--mode='.Length)
            $Mode = $val.ToLowerInvariant()
            $SkepticsArgs.Add("--mode=$val")
            $i++
        }
        '--repo' {
            Require-Val $arg $i $RawArgs.Count
            $RepoHost = [string]$RawArgs[$i + 1]
            $SkepticsArgs.Add('--repo')
            $SkepticsArgs.Add('/workspace')
            $i += 2
        }
        '--repo=*' {
            $RepoHost = $arg.Substring('--repo='.Length)
            $SkepticsArgs.Add('--repo=/workspace')
            $i++
        }
        '--diff' {
            Require-Val $arg $i $RawArgs.Count
            $HasDiff = $true
            $SkepticsArgs.Add('--diff')
            $SkepticsArgs.Add([string]$RawArgs[$i + 1])
            $i += 2
        }
        '--diff=*' {
            $HasDiff = $true
            $SkepticsArgs.Add($arg)
            $i++
        }
        '--target' {
            Require-Val $arg $i $RawArgs.Count
            $val = [string]$RawArgs[$i + 1]
            $abs = Resolve-AbsPath $val
            if (-not (Test-Path -LiteralPath $abs)) { Fail "--target path not found: $val" }
            $TargetIdx++
            $base = [System.IO.Path]::GetFileName($abs.TrimEnd('\', '/'))
            $cpath = "/input/$($TargetIdx.ToString('00'))-$base"
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${abs}:${cpath}:ro")
            $SkepticsArgs.Add('--target')
            $SkepticsArgs.Add($cpath)
            $i += 2
        }
        '--target=*' {
            $val = $arg.Substring('--target='.Length)
            $abs = Resolve-AbsPath $val
            if (-not (Test-Path -LiteralPath $abs)) { Fail "--target path not found: $val" }
            $TargetIdx++
            $base = [System.IO.Path]::GetFileName($abs.TrimEnd('\', '/'))
            $cpath = "/input/$($TargetIdx.ToString('00'))-$base"
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${abs}:${cpath}:ro")
            $SkepticsArgs.Add("--target=$cpath")
            $i++
        }
        '--rules' {
            Require-Val $arg $i $RawArgs.Count
            $val = [string]$RawArgs[$i + 1]
            $abs = Resolve-AbsPath $val
            if (-not (Test-Path -LiteralPath $abs)) { Fail "--rules path not found: $val" }
            $RulesIdx++
            $base = [System.IO.Path]::GetFileName($abs.TrimEnd('\', '/'))
            $cpath = "/rules/$($RulesIdx.ToString('00'))-$base"
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${abs}:${cpath}:ro")
            $SkepticsArgs.Add('--rules')
            $SkepticsArgs.Add($cpath)
            $i += 2
        }
        '--rules=*' {
            $val = $arg.Substring('--rules='.Length)
            $abs = Resolve-AbsPath $val
            if (-not (Test-Path -LiteralPath $abs)) { Fail "--rules path not found: $val" }
            $RulesIdx++
            $base = [System.IO.Path]::GetFileName($abs.TrimEnd('\', '/'))
            $cpath = "/rules/$($RulesIdx.ToString('00'))-$base"
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${abs}:${cpath}:ro")
            $SkepticsArgs.Add("--rules=$cpath")
            $i++
        }
        '--task-file' {
            Require-Val $arg $i $RawArgs.Count
            $val = [string]$RawArgs[$i + 1]
            $abs = Resolve-AbsPath $val
            if (-not (Test-Path -LiteralPath $abs -PathType Leaf)) { Fail "--task-file not found: $val" }
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${abs}:/task/task.txt:ro")
            $SkepticsArgs.Add('--task-file')
            $SkepticsArgs.Add('/task/task.txt')
            $i += 2
        }
        '--task-file=*' {
            $val = $arg.Substring('--task-file='.Length)
            $abs = Resolve-AbsPath $val
            if (-not (Test-Path -LiteralPath $abs -PathType Leaf)) { Fail "--task-file not found: $val" }
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${abs}:/task/task.txt:ro")
            $SkepticsArgs.Add('--task-file=/task/task.txt')
            $i++
        }
        '--config' {
            Require-Val $arg $i $RawArgs.Count
            $val = [string]$RawArgs[$i + 1]
            $abs = Resolve-AbsPath $val
            if (-not (Test-Path -LiteralPath $abs -PathType Leaf)) { Fail "--config not found: $val" }
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${abs}:/config/config.yaml:ro")
            $SkepticsArgs.Add('--config')
            $SkepticsArgs.Add('/config/config.yaml')
            $i += 2
        }
        '--config=*' {
            $val = $arg.Substring('--config='.Length)
            $abs = Resolve-AbsPath $val
            if (-not (Test-Path -LiteralPath $abs -PathType Leaf)) { Fail "--config not found: $val" }
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${abs}:/config/config.yaml:ro")
            $SkepticsArgs.Add('--config=/config/config.yaml')
            $i++
        }
        '--out' {
            Require-Val $arg $i $RawArgs.Count
            $OutRaw = [string]$RawArgs[$i + 1]
            $i += 2
        }
        '--out=*' {
            $OutRaw = $arg.Substring('--out='.Length)
            $i++
        }
        '--json-out' {
            Require-Val $arg $i $RawArgs.Count
            $JsonOutRaw = [string]$RawArgs[$i + 1]
            $i += 2
        }
        '--json-out=*' {
            $JsonOutRaw = $arg.Substring('--json-out='.Length)
            $i++
        }
        default {
            $SkepticsArgs.Add($arg)
            $i++
        }
    }
}

# Determine host repository root for fail-closed output-path protection.
$HostRepoRoot = $null
if ($RepoHost) {
    $absRepo = Resolve-AbsPath $RepoHost
    if (-not (Test-Path -LiteralPath $absRepo -PathType Container)) { Fail "--repo directory not found: $RepoHost" }
    $HostRepoRoot = $absRepo
} else {
    $gitTop = $null
    try {
        $gitTop = (& git rev-parse --show-toplevel 2>$null)
    } catch {
        $gitTop = $null
    }
    if ($LASTEXITCODE -eq 0 -and $gitTop) {
        $HostRepoRoot = [System.IO.Path]::GetFullPath(($gitTop | Select-Object -First 1).Trim())
    } else {
        $HostRepoRoot = [System.IO.Path]::GetFullPath((Get-Location).Path)
    }
}

$Subcmd = if ($SkepticsArgs.Count -gt 0) { $SkepticsArgs[0] } else { '' }

# Fail-closed BAR mount discipline: never combine --mode bar with --repo (without --diff).
if ($Mode -eq 'bar' -and $RepoHost -and (-not $HasDiff)) {
    Fail '--mode bar cannot be combined with --repo (without --diff); BAR must never mount the repository'
}

if ($Subcmd -eq 'probe' -and $RepoHost) {
    Fail 'probe does not accept --repo'
}

# Mount /workspace:ro ONLY when CAR, --repo, or --diff is explicitly requested (never for probe).
if ($Subcmd -ne 'probe' -and ($Mode -eq 'car' -or $RepoHost -or $HasDiff)) {
    if ($RepoHost) {
        $WsHost = $HostRepoRoot
    } else {
        $WsHost = [System.IO.Path]::GetFullPath((Get-Location).Path)
        # Inject --repo /workspace right after the subcommand because WORKDIR is /tmp.
        if ($SkepticsArgs.Count -gt 0) {
            $SkepticsArgs.Insert(1, '--repo')
            $SkepticsArgs.Insert(2, '/workspace')
        }
    }
    if (-not (Test-Path -LiteralPath $WsHost -PathType Container)) { Fail "workspace directory not found: $WsHost" }
    $DockerMounts.Add('-v')
    $DockerMounts.Add("${WsHost}:/workspace:ro")
}

# Validate dedicated --out-dir (must be outside host repo).
$OutDirAbs = $null
if ($OutDirHost) {
    $OutDirAbs = Resolve-AbsPath $OutDirHost
    if (-not (Test-Path -LiteralPath $OutDirAbs -PathType Container)) { Fail "--out-dir directory not found: $OutDirHost" }
    if (Test-InsideDir $OutDirAbs $HostRepoRoot) {
        Fail "--out-dir '$OutDirHost' is inside host repository '$HostRepoRoot'; choose a directory outside the repository"
    }
    $DockerMounts.Add('-v')
    $DockerMounts.Add("${OutDirAbs}:/out:rw")
}

$script:AutoOutDir = $null
function Add-OutFlag([string]$Flag, [string]$RawVal, [string]$MountPoint) {
    $cpath = $null
    if ($OutDirAbs) {
        if ($RawVal -notmatch '[/\\]') {
            $cpath = "/out/$RawVal"
        } else {
            $cand = Resolve-AbsPath $RawVal
            if (Test-InsideDir $cand $HostRepoRoot) {
                Fail "$Flag '$RawVal' points inside host repository '$HostRepoRoot'; host repo is never mounted read-write"
            }
            if (Test-InsideDir $cand $OutDirAbs) {
                $rel = $cand.Substring($OutDirAbs.TrimEnd('\', '/').Length).TrimStart('\', '/').Replace('\', '/')
                $cpath = "/out/$rel"
            } else {
                Fail "$Flag '$RawVal' is outside --out-dir '$OutDirHost'"
            }
        }
    } else {
        $cand = Resolve-AbsPath $RawVal
        if (Test-InsideDir $cand $HostRepoRoot) {
            Fail "$Flag '$RawVal' points inside host repository '$HostRepoRoot'; write to stdout or use --out-dir outside the repository"
        }
        $parent = [System.IO.Path]::GetDirectoryName($cand)
        if (-not $parent -or -not (Test-Path -LiteralPath $parent -PathType Container)) {
            Fail "parent directory for $Flag does not exist: $parent"
        }
        if (Test-InsideDir $parent $HostRepoRoot) {
            Fail "parent directory for $Flag is inside host repository '$HostRepoRoot'"
        }
        $fileName = [System.IO.Path]::GetFileName($cand)
        if (-not $script:AutoOutDir) {
            $script:AutoOutDir = $parent
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${parent}:/out:rw")
            $cpath = "/out/$fileName"
        } elseif ($script:AutoOutDir.Equals($parent, [System.StringComparison]::OrdinalIgnoreCase)) {
            $cpath = "/out/$fileName"
        } else {
            $DockerMounts.Add('-v')
            $DockerMounts.Add("${parent}:${MountPoint}:rw")
            $cpath = "${MountPoint}/$fileName"
        }
    }
    $SkepticsArgs.Add($Flag)
    $SkepticsArgs.Add($cpath)
}

if ($OutRaw) { Add-OutFlag '--out' $OutRaw '/out' }
if ($JsonOutRaw) { Add-OutFlag '--json-out' $JsonOutRaw '/out-json' }

# Container home directory for optional host auth mounts.
$ContainerHome = if ($UidDrop) { '/home/skeptics-reviewer' } else { '/home/skeptics' }

if ($ClaudeAuthHost) {
    $absAuth = Resolve-AbsPath $ClaudeAuthHost
    if (-not (Test-Path -LiteralPath $absAuth -PathType Container)) { Fail "--claude-auth directory not found: $ClaudeAuthHost" }
    $DockerMounts.Add('-v')
    $DockerMounts.Add("${absAuth}:${ContainerHome}/.claude:ro")
}
if ($GeminiAuthHost) {
    $absAuth = Resolve-AbsPath $GeminiAuthHost
    if (-not (Test-Path -LiteralPath $absAuth -PathType Container)) { Fail "--gemini-auth directory not found: $GeminiAuthHost" }
    $DockerMounts.Add('-v')
    $DockerMounts.Add("${absAuth}:${ContainerHome}/.gemini:ro")
}

$DockerArgs = [System.Collections.Generic.List[string]]::new()
foreach ($flag in @(
    'run',
    '--rm',
    '--read-only',
    '--tmpfs', '/tmp:rw,noexec,nosuid,size=256m',
    '--tmpfs', '/home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m',
    '--cap-drop=ALL',
    '--security-opt=no-new-privileges',
    '--add-host=host.docker.internal:host-gateway'
)) {
    $DockerArgs.Add($flag)
}

if ($UidDrop) {
    foreach ($flag in @(
        '--user', '0:0',
        '--cap-add=SETUID',
        '--cap-add=SETGID',
        '--cap-add=CHOWN',
        '--cap-add=KILL',
        '-e', 'SKEPTICS_REVIEWER_UID=10001',
        '-e', 'SKEPTICS_REVIEWER_GID=10001',
        '-e', 'SKEPTICS_REVIEWER_HOME=/home/skeptics-reviewer',
        '--tmpfs', '/home/skeptics-reviewer:rw,nosuid,uid=10001,gid=10001,size=64m'
    )) {
        $DockerArgs.Add($flag)
    }
}

foreach ($envVar in @('OLLAMA_HOST', 'CLAUDE_CODE_OAUTH_TOKEN')) {
    $val = [System.Environment]::GetEnvironmentVariable($envVar)
    if (-not [string]::IsNullOrEmpty($val)) {
        $DockerArgs.Add('-e')
        $DockerArgs.Add($envVar)
    }
}

foreach ($m in $DockerMounts) { $DockerArgs.Add($m) }
$DockerArgs.Add($Image)
foreach ($a in $SkepticsArgs) { $DockerArgs.Add($a) }

& docker @DockerArgs
exit $LASTEXITCODE
