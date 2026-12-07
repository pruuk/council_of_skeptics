#!/usr/bin/env bash
set -euo pipefail

IMAGE="${SKEPTICS_DOCKER_IMAGE:-skeptics:local}"

die() {
  printf 'skeptics-docker: error: %s\n' "$1" >&2
  exit 1
}

abs_path() {
  local p="$1"
  if [ -d "$p" ]; then
    (cd "$p" && pwd -P)
  elif [ -e "$p" ]; then
    local dir base
    dir="$(dirname "$p")"
    base="$(basename "$p")"
    printf '%s/%s\n' "$(cd "$dir" && pwd -P)" "$base"
  else
    local dir base
    dir="$(dirname "$p")"
    base="$(basename "$p")"
    if [ -d "$dir" ]; then
      printf '%s/%s\n' "$(cd "$dir" && pwd -P)" "$base"
    else
      case "$p" in
        /*) printf '%s\n' "$p" ;;
        *)  printf '%s/%s\n' "$(pwd -P)" "$p" ;;
      esac
    fi
  fi
}

is_inside_dir() {
  local cand="${1%/}"
  local root="${2%/}"
  if [ "$cand" = "$root" ]; then
    return 0
  fi
  case "$cand" in
    "$root"/*) return 0 ;;
    *) return 1 ;;
  esac
}

UID_DROP=0
CLAUDE_AUTH_HOST=""
GEMINI_AUTH_HOST=""
OUT_DIR_HOST=""

MODE=""
REPO_HOST=""
HAS_DIFF=0
OUT_RAW=""
JSON_OUT_RAW=""

TARGET_IDX=0
RULES_IDX=0

DOCKER_MOUNTS=()
SKEPTICS_ARGS=()

require_val() {
  local flag="$1"
  local remaining="$2"
  if [ "$remaining" -lt 2 ]; then
    die "missing value for ${flag}"
  fi
}

while [ "$#" -gt 0 ]; do
  arg="$1"
  case "$arg" in
    --uid-drop)
      UID_DROP=1
      shift
      ;;
    --claude-auth)
      require_val "$arg" "$#"
      CLAUDE_AUTH_HOST="$2"
      shift 2
      ;;
    --claude-auth=*)
      CLAUDE_AUTH_HOST="${arg#*=}"
      shift
      ;;
    --gemini-auth)
      require_val "$arg" "$#"
      GEMINI_AUTH_HOST="$2"
      shift 2
      ;;
    --gemini-auth=*)
      GEMINI_AUTH_HOST="${arg#*=}"
      shift
      ;;
    --out-dir)
      require_val "$arg" "$#"
      OUT_DIR_HOST="$2"
      shift 2
      ;;
    --out-dir=*)
      OUT_DIR_HOST="${arg#*=}"
      shift
      ;;
    --mode)
      require_val "$arg" "$#"
      MODE="$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]')"
      SKEPTICS_ARGS+=("--mode" "$2")
      shift 2
      ;;
    --mode=*)
      val="${arg#*=}"
      MODE="$(printf '%s' "$val" | tr '[:upper:]' '[:lower:]')"
      SKEPTICS_ARGS+=("--mode=${val}")
      shift
      ;;
    --repo)
      require_val "$arg" "$#"
      REPO_HOST="$2"
      SKEPTICS_ARGS+=("--repo" "/workspace")
      shift 2
      ;;
    --repo=*)
      REPO_HOST="${arg#*=}"
      SKEPTICS_ARGS+=("--repo=/workspace")
      shift
      ;;
    --diff)
      require_val "$arg" "$#"
      HAS_DIFF=1
      SKEPTICS_ARGS+=("--diff" "$2")
      shift 2
      ;;
    --diff=*)
      HAS_DIFF=1
      SKEPTICS_ARGS+=("$arg")
      shift
      ;;
    --target)
      require_val "$arg" "$#"
      val="$2"
      [ -e "$val" ] || die "--target path not found: ${val}"
      abs="$(abs_path "$val")"
      TARGET_IDX=$((TARGET_IDX + 1))
      cpath="/input/$(printf '%02d' "$TARGET_IDX")-$(basename "$abs")"
      DOCKER_MOUNTS+=("-v" "${abs}:${cpath}:ro")
      SKEPTICS_ARGS+=("--target" "$cpath")
      shift 2
      ;;
    --target=*)
      val="${arg#*=}"
      [ -e "$val" ] || die "--target path not found: ${val}"
      abs="$(abs_path "$val")"
      TARGET_IDX=$((TARGET_IDX + 1))
      cpath="/input/$(printf '%02d' "$TARGET_IDX")-$(basename "$abs")"
      DOCKER_MOUNTS+=("-v" "${abs}:${cpath}:ro")
      SKEPTICS_ARGS+=("--target=${cpath}")
      shift
      ;;
    --rules)
      require_val "$arg" "$#"
      val="$2"
      [ -e "$val" ] || die "--rules path not found: ${val}"
      abs="$(abs_path "$val")"
      RULES_IDX=$((RULES_IDX + 1))
      cpath="/rules/$(printf '%02d' "$RULES_IDX")-$(basename "$abs")"
      DOCKER_MOUNTS+=("-v" "${abs}:${cpath}:ro")
      SKEPTICS_ARGS+=("--rules" "$cpath")
      shift 2
      ;;
    --rules=*)
      val="${arg#*=}"
      [ -e "$val" ] || die "--rules path not found: ${val}"
      abs="$(abs_path "$val")"
      RULES_IDX=$((RULES_IDX + 1))
      cpath="/rules/$(printf '%02d' "$RULES_IDX")-$(basename "$abs")"
      DOCKER_MOUNTS+=("-v" "${abs}:${cpath}:ro")
      SKEPTICS_ARGS+=("--rules=${cpath}")
      shift
      ;;
    --task-file)
      require_val "$arg" "$#"
      val="$2"
      [ -f "$val" ] || die "--task-file not found: ${val}"
      abs="$(abs_path "$val")"
      DOCKER_MOUNTS+=("-v" "${abs}:/task/task.txt:ro")
      SKEPTICS_ARGS+=("--task-file" "/task/task.txt")
      shift 2
      ;;
    --task-file=*)
      val="${arg#*=}"
      [ -f "$val" ] || die "--task-file not found: ${val}"
      abs="$(abs_path "$val")"
      DOCKER_MOUNTS+=("-v" "${abs}:/task/task.txt:ro")
      SKEPTICS_ARGS+=("--task-file=/task/task.txt")
      shift
      ;;
    --config)
      require_val "$arg" "$#"
      val="$2"
      [ -f "$val" ] || die "--config not found: ${val}"
      abs="$(abs_path "$val")"
      DOCKER_MOUNTS+=("-v" "${abs}:/config/config.yaml:ro")
      SKEPTICS_ARGS+=("--config" "/config/config.yaml")
      shift 2
      ;;
    --config=*)
      val="${arg#*=}"
      [ -f "$val" ] || die "--config not found: ${val}"
      abs="$(abs_path "$val")"
      DOCKER_MOUNTS+=("-v" "${abs}:/config/config.yaml:ro")
      SKEPTICS_ARGS+=("--config=/config/config.yaml")
      shift
      ;;
    --out)
      require_val "$arg" "$#"
      OUT_RAW="$2"
      shift 2
      ;;
    --out=*)
      OUT_RAW="${arg#*=}"
      shift
      ;;
    --json-out)
      require_val "$arg" "$#"
      JSON_OUT_RAW="$2"
      shift 2
      ;;
    --json-out=*)
      JSON_OUT_RAW="${arg#*=}"
      shift
      ;;
    *)
      SKEPTICS_ARGS+=("$arg")
      shift
      ;;
  esac
done

# Determine host repository root for fail-closed output-path protection.
if [ -n "$REPO_HOST" ]; then
  [ -d "$REPO_HOST" ] || die "--repo directory not found: ${REPO_HOST}"
  HOST_REPO_ROOT="$(abs_path "$REPO_HOST")"
elif git_top="$(git rev-parse --show-toplevel 2>/dev/null)"; then
  HOST_REPO_ROOT="$(abs_path "$git_top")"
else
  HOST_REPO_ROOT="$(pwd -P)"
fi

SUBCMD="${SKEPTICS_ARGS[0]:-}"

# Fail-closed BAR mount discipline: never combine --mode bar with --repo (without --diff).
if [ "$MODE" = "bar" ] && [ -n "$REPO_HOST" ] && [ "$HAS_DIFF" -eq 0 ]; then
  die "--mode bar cannot be combined with --repo (without --diff); BAR must never mount the repository"
fi

if [ "$SUBCMD" = "probe" ] && [ -n "$REPO_HOST" ]; then
  die "probe does not accept --repo"
fi

# Mount /workspace:ro ONLY when CAR, --repo, or --diff is explicitly requested (never for probe).
if [ "$SUBCMD" != "probe" ] && { [ "$MODE" = "car" ] || [ -n "$REPO_HOST" ] || [ "$HAS_DIFF" -eq 1 ]; }; then
  if [ -n "$REPO_HOST" ]; then
    WS_HOST="$HOST_REPO_ROOT"
  else
    WS_HOST="$(pwd -P)"
    # Inject --repo /workspace right after the subcommand because WORKDIR is /tmp.
    if [ "${#SKEPTICS_ARGS[@]}" -gt 0 ]; then
      SKEPTICS_ARGS=("${SKEPTICS_ARGS[0]}" "--repo" "/workspace" "${SKEPTICS_ARGS[@]:1}")
    fi
  fi
  [ -d "$WS_HOST" ] || die "workspace directory not found: ${WS_HOST}"
  DOCKER_MOUNTS+=("-v" "${WS_HOST}:/workspace:ro")
fi

# Validate dedicated --out-dir (must be outside host repo).
OUT_DIR_ABS=""
if [ -n "$OUT_DIR_HOST" ]; then
  [ -d "$OUT_DIR_HOST" ] || die "--out-dir directory not found: ${OUT_DIR_HOST}"
  OUT_DIR_ABS="$(abs_path "$OUT_DIR_HOST")"
  if is_inside_dir "$OUT_DIR_ABS" "$HOST_REPO_ROOT"; then
    die "--out-dir '${OUT_DIR_HOST}' is inside host repository '${HOST_REPO_ROOT}'; choose a directory outside the repository"
  fi
  DOCKER_MOUNTS+=("-v" "${OUT_DIR_ABS}:/out:rw")
fi

AUTO_OUT_DIR=""
handle_out_flag() {
  local flag="$1"
  local raw="$2"
  local mount_point="$3"
  local cand cpath

  if [ -n "$OUT_DIR_ABS" ]; then
    case "$raw" in
      */*)
        cand="$(abs_path "$raw")"
        if is_inside_dir "$cand" "$HOST_REPO_ROOT"; then
          die "${flag} '${raw}' points inside host repository '${HOST_REPO_ROOT}'; host repo is never mounted read-write"
        fi
        if is_inside_dir "$cand" "$OUT_DIR_ABS"; then
          local rel="${cand#"${OUT_DIR_ABS%/}/"}"
          cpath="/out/${rel}"
        else
          die "${flag} '${raw}' is outside --out-dir '${OUT_DIR_HOST}'"
        fi
        ;;
      *)
        cpath="/out/${raw}"
        ;;
    esac
  else
    cand="$(abs_path "$raw")"
    if is_inside_dir "$cand" "$HOST_REPO_ROOT"; then
      die "${flag} '${raw}' points inside host repository '${HOST_REPO_ROOT}'; write to stdout or use --out-dir outside the repository"
    fi
    local parent
    parent="$(dirname "$cand")"
    [ -d "$parent" ] || die "parent directory for ${flag} does not exist: ${parent}"
    if is_inside_dir "$parent" "$HOST_REPO_ROOT"; then
      die "parent directory for ${flag} is inside host repository '${HOST_REPO_ROOT}'"
    fi
    if [ -z "$AUTO_OUT_DIR" ]; then
      AUTO_OUT_DIR="$parent"
      DOCKER_MOUNTS+=("-v" "${parent}:/out:rw")
      cpath="/out/$(basename "$cand")"
    elif [ "$AUTO_OUT_DIR" = "$parent" ]; then
      cpath="/out/$(basename "$cand")"
    else
      DOCKER_MOUNTS+=("-v" "${parent}:${mount_point}:rw")
      cpath="${mount_point}/$(basename "$cand")"
    fi
  fi

  SKEPTICS_ARGS+=("$flag" "$cpath")
}

if [ -n "$OUT_RAW" ]; then
  handle_out_flag "--out" "$OUT_RAW" "/out"
fi
if [ -n "$JSON_OUT_RAW" ]; then
  handle_out_flag "--json-out" "$JSON_OUT_RAW" "/out-json"
fi

# Container home directory for optional host auth mounts.
CONTAINER_HOME="/home/skeptics"
if [ "$UID_DROP" -eq 1 ]; then
  CONTAINER_HOME="/home/skeptics-reviewer"
fi

if [ -n "$CLAUDE_AUTH_HOST" ]; then
  [ -d "$CLAUDE_AUTH_HOST" ] || die "--claude-auth directory not found: ${CLAUDE_AUTH_HOST}"
  DOCKER_MOUNTS+=("-v" "$(abs_path "$CLAUDE_AUTH_HOST"):${CONTAINER_HOME}/.claude:ro")
fi
if [ -n "$GEMINI_AUTH_HOST" ]; then
  [ -d "$GEMINI_AUTH_HOST" ] || die "--gemini-auth directory not found: ${GEMINI_AUTH_HOST}"
  DOCKER_MOUNTS+=("-v" "$(abs_path "$GEMINI_AUTH_HOST"):${CONTAINER_HOME}/.gemini:ro")
fi

DOCKER_ARGS=(
  --rm
  --read-only
  --tmpfs /tmp:rw,noexec,nosuid,size=256m
  --tmpfs /home/skeptics:rw,nosuid,uid=10000,gid=10000,size=64m
  --cap-drop=ALL
  --security-opt=no-new-privileges
  --add-host=host.docker.internal:host-gateway
)

if [ "$UID_DROP" -eq 1 ]; then
  DOCKER_ARGS+=(
    --user 0:0
    --cap-add=SETUID
    --cap-add=SETGID
    --cap-add=CHOWN
    --cap-add=KILL
    -e SKEPTICS_REVIEWER_UID=10001
    -e SKEPTICS_REVIEWER_GID=10001
    -e SKEPTICS_REVIEWER_HOME=/home/skeptics-reviewer
    --tmpfs /home/skeptics-reviewer:rw,nosuid,uid=10001,gid=10001,size=64m
  )
fi

# Forward opt-in host provider env vars if set (subscription-only CLIs strip paid API keys).
for env_var in OLLAMA_HOST CLAUDE_CODE_OAUTH_TOKEN; do
  if [ -n "${!env_var:-}" ]; then
    DOCKER_ARGS+=(-e "$env_var")
  fi
done

export MSYS_NO_PATHCONV=1
exec docker run "${DOCKER_ARGS[@]}" "${DOCKER_MOUNTS[@]+"${DOCKER_MOUNTS[@]}"}" "$IMAGE" "${SKEPTICS_ARGS[@]+"${SKEPTICS_ARGS[@]}"}"
