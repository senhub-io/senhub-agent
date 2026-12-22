#!/usr/bin/env bash
# Validate LATEST_FROM, the branch a manual run may publish as the `latest`
# documentation line instead of master. On 2026-09-14, two manual runs from
# integ/release-055 overwrote a published line with that branch's state.
# Therefore allow only docs/latest-* branches, and only from a manual run
# started on master, so the workflow and this script are master's versions.
# This script only chooses the source; the workflow still checks that the
# documented release is public.
set -euo pipefail
export LC_ALL=C

LATEST_FROM="${LATEST_FROM:-}"
GITHUB_EVENT_NAME="${GITHUB_EVENT_NAME:-}"
GITHUB_REF="${GITHUB_REF:-}"
GITHUB_REF_NAME="${GITHUB_REF_NAME:-}"

refuse() {
    printf '::error::%s\n' "$1"
    exit 1
}

if [[ -z $LATEST_FROM ]]; then
    exit 0
fi

[[ $GITHUB_EVENT_NAME == workflow_dispatch ]] ||
    refuse 'LATEST_FROM is allowed only for a manual workflow dispatch.'

# A tag named master has the same GITHUB_REF_NAME, so check both values.
[[ $GITHUB_REF == refs/heads/master && $GITHUB_REF_NAME == master ]] ||
    refuse 'A manual run using LATEST_FROM must be started on master.'

# Do not use grep: it matches per line, rather than against the whole value.
latest_from_regex='^docs/latest-[a-z0-9][a-z0-9.-]*$'
[[ $LATEST_FROM =~ $latest_from_regex ]] ||
    refuse 'LATEST_FROM must name a docs/latest-* branch with a valid suffix.'

if ! git ls-remote --exit-code origin "refs/heads/$LATEST_FROM" >/dev/null; then
    refuse 'LATEST_FROM must name an existing branch on origin.'
fi

printf 'ref=refs/heads/%s\n' "$LATEST_FROM" >> "$GITHUB_OUTPUT"
