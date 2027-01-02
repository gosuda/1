#!/usr/bin/env bash
# Keep organization rules in this checkout. Only personal global rules go home.
# Optional telemetry stays in the checkout; this script never publishes.
set -euo pipefail

TOP=$(git rev-parse --show-toplevel 2>/dev/null) || { echo "retrospect-sync: run inside a gosuda/0 checkout" >&2; exit 1; }
cd "$TOP"

USER_HANDLE="${RETROSPECT_USER:-}"
TELEMETRY_SNAP=""
PROJECTS=()

while [ $# -gt 0 ]; do
  case "$1" in
    --user)
      USER_HANDLE="${2:?missing value for --user}"
      shift 2
      ;;
    --project)
      PROJECTS+=(--project "${2:?missing canonical project ID}")
      shift 2
      ;;
    --telemetry)
      if [ $# -ge 2 ] && [[ ! "$2" =~ ^- ]]; then
        TELEMETRY_SNAP="$2"
        shift 2
      else
        TELEMETRY_SNAP="latest"
        shift
      fi
      ;;
    -h|--help)
      echo "usage: retrospect-sync.sh [--user <github-login>] [--telemetry [<snapshot-id>] --project <canonical-id> ...]"
      exit 0
      ;;
    *)
      echo "retrospect-sync: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

if { [ -n "$TELEMETRY_SNAP" ] && [ "${#PROJECTS[@]}" -eq 0 ]; } ||
   { [ -z "$TELEMETRY_SNAP" ] && [ "${#PROJECTS[@]}" -ne 0 ]; }; then
  echo "retrospect-sync: use --telemetry and --project together" >&2
  exit 2
fi

if [ "$(git config --bool core.sparseCheckout 2>/dev/null || true)" = "true" ]; then
  if [ ! -d "$TOP/corp/retrospect-insights" ]; then
    git sparse-checkout add corp/retrospect-insights
  fi
fi

VAULT="$TOP/corp/retrospect-insights"
if ! command -v retrospect >/dev/null 2>&1; then
  echo "retrospect-sync: 'retrospect' CLI not found in PATH." >&2
  echo "  Install with: go install github.com/gosuda/AgentRetrospect/cmd/retrospect@latest" >&2
  echo "  Baseline org rules remain active in .agents/rules/gosuda-judgment.md." >&2
  exit 0
fi

if [ -z "$USER_HANDLE" ] && command -v gh >/dev/null 2>&1; then
  USER_HANDLE=$(gh api user --jq .login 2>/dev/null || true)
fi
[ -n "$USER_HANDLE" ] || { echo "retrospect-sync: supply --user <login>" >&2; exit 1; }

ARGS=(sync --offline --user "$USER_HANDLE" --dir "$VAULT")
if [ -n "$TELEMETRY_SNAP" ]; then
  ARGS+=(--snapshot "$TELEMETRY_SNAP" "${PROJECTS[@]}")
fi
MSYS2_ARG_CONV_EXCL='//' retrospect "${ARGS[@]}"
