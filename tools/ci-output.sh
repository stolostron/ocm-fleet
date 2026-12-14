#!/usr/bin/env bash
# GitHub Actions custom shell: capture complete output without buffering it in
# memory. Keep the log on disk while running, including if the runner stops us.
set -euo pipefail

mkdir -p "${RUNNER_TEMP:?}/ci-logs"
log=$(mktemp "$RUNNER_TEMP/ci-logs/step-XXXXXXXXXXXX")

export NX_TUI=false

name=$(basename "$log")
token="ci-output-$name"
status=0
if [ "${CI_STREAM_OUTPUT:-false}" = "true" ]; then
  export NX_DEFAULT_OUTPUT_STYLE=stream-without-prefixes
  # Test output is data, not GitHub workflow commands.
  printf '::stop-commands::%s\n' "$token"
  bash --noprofile --norc -e -o pipefail "$1" 2>&1 | tee "$log" || status=$?
  printf '\n::%s::\n' "$token"
else
  # Inline failed Nx task output while collapsing passing tasks.
  export NX_DEFAULT_OUTPUT_STYLE=static-failures-only
  bash --noprofile --norc -e -o pipefail "$1" >"$log" 2>&1 || status=$?
fi
if [ "$status" -eq 0 ]; then
  rm -- "$log"
  exit 0
fi

printf '::error::Command failed (exit %s). Download ci-logs artifacts for the original log (%s).\n' "$status" "$name"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  printf '\nCommand failed (exit %s). See the failed step for complete output or download the **ci-logs** artifact (`%s`).\n' "$status" "$name" >> "$GITHUB_STEP_SUMMARY"
fi

if [ "${CI_STREAM_OUTPUT:-false}" != "true" ]; then
  printf '::group::Complete failure output (%s)\n' "$name"
  printf '::stop-commands::%s\n' "$token"
  cat -- "$log"
  printf '\n::%s::\n' "$token"
  printf '::endgroup::\n'
fi
exit "$status"
