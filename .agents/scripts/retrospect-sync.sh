#!/usr/bin/env bash
# Synchronizes //corp/retrospect-insights active judgment (gosuda + member handle)
# to local coding agent rule files, initializes corp/retrospect-insights/<login> if
# missing, and optionally exports privacy-safe steering telemetry.
#
# Usage:
#   bash .agents/scripts/retrospect-sync.sh [--user <github-login>] [--telemetry [<snapshot-id>]]
set -euo pipefail

TOP=$(git rev-parse --show-toplevel 2>/dev/null) || { echo "retrospect-sync: run inside a gosuda/0 checkout" >&2; exit 1; }
cd "$TOP"

USER_HANDLE="${RETROSPECT_USER:-}"
TELEMETRY_SNAP=""
DO_TELEMETRY=0

while [ $# -gt 0 ]; do
  case "$1" in
    --user)
      USER_HANDLE="${2:?missing value for --user}"
      shift 2
      ;;
    --telemetry)
      DO_TELEMETRY=1
      if [ $# -ge 2 ] && [[ ! "$2" =~ ^- ]]; then
        TELEMETRY_SNAP="$2"
        shift 2
      else
        TELEMETRY_SNAP="latest"
        shift
      fi
      ;;
    -h|--help)
      echo "usage: retrospect-sync.sh [--user <github-login>] [--telemetry [<snapshot-id>]]"
      exit 0
      ;;
    *)
      echo "retrospect-sync: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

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

if [ -n "$USER_HANDLE" ]; then
  retrospect insight init --user "$USER_HANDLE" --dir "$VAULT" >/dev/null
  OWNERS_FILE="$VAULT/$USER_HANDLE/OWNERS"
  if [ ! -f "$OWNERS_FILE" ]; then
    printf 'set noparent\n@%s\n' "$USER_HANDLE" >"$OWNERS_FILE"
  fi
fi

USERS=(--user gosuda)
if [ -n "$USER_HANDLE" ] && [ "$USER_HANDLE" != "gosuda" ]; then
  USERS+=(--user "$USER_HANDLE")
fi

GEMINI_RULE="${HOME}/.gemini/config/rules/gosuda-judgment.md"
mkdir -p "$(dirname "$GEMINI_RULE")"
retrospect insight sync --dir "$VAULT" "${USERS[@]}" --scope taste,trait --target "$GEMINI_RULE" --force

if [ "$DO_TELEMETRY" -eq 1 ]; then
  [ -n "$USER_HANDLE" ] || { echo "retrospect-sync: --telemetry requires --user <login> or authenticated gh CLI" >&2; exit 1; }
  retrospect insight telemetry --user "$USER_HANDLE" --dir "$VAULT" --snapshot "$TELEMETRY_SNAP"
fi
