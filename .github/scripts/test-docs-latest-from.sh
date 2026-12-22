#!/usr/bin/env bash
# The branch lookup is stubbed by a `git` placed first in PATH by this test
# only; the script itself has no test hook, so the workflow cannot reach the
# stub.
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="$script_dir/docs-latest-from.sh"

work=$(mktemp -d "${TMPDIR:-/tmp}/test-docs-latest-from.XXXXXX")
trap 'rm -rf "$work"' EXIT

mkdir -p "$work/bin"
cat > "$work/bin/git" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$GIT_STUB_LOG"
if [ "$#" -eq 4 ] &&
    [ "$1" = "ls-remote" ] &&
    [ "$2" = "--exit-code" ] &&
    [ "$3" = "origin" ]; then
    case $4 in
        refs/heads/docs/latest-073-naming|refs/heads/docs/latest-0.7.3)
            exit 0
            ;;
    esac
fi
exit 2
STUB
chmod +x "$work/bin/git"

M=refs/heads/master
D=workflow_dispatch
event_message='LATEST_FROM is allowed only for a manual workflow dispatch.'
master_message='A manual run using LATEST_FROM must be started on master.'
name_message='LATEST_FROM must name a docs/latest-* branch with a valid suffix.'
existence_message='LATEST_FROM must name an existing branch on origin.'

passed=0
failed=0
run_status=0

run_case() {
    local value=$1
    local event=$2
    local ref=$3
    local ref_name=${ref#refs/heads/}
    ref_name=${ref_name#refs/tags/}

    : > "$work/output"
    : > "$work/git-log"
    if env \
        PATH="$work/bin:$PATH" \
        GIT_STUB_LOG="$work/git-log" \
        LATEST_FROM="$value" \
        GITHUB_EVENT_NAME="$event" \
        GITHUB_REF="$ref" \
        GITHUB_REF_NAME="$ref_name" \
        GITHUB_OUTPUT="$work/output" \
        bash "$script" > "$work/stdout" 2>&1; then
        run_status=0
    else
        run_status=$?
    fi
}

pass() {
    printf 'ok   %s\n' "$1"
    passed=$((passed + 1))
}

fail() {
    local name=$1
    printf 'FAIL %s\n' "$name"
    printf 'status: %s\n' "$run_status"
    printf '%s\n' '--- stdout+stderr ---'
    cat "$work/stdout"
    printf '%s\n' '--- output ---'
    cat "$work/output"
    printf '%s\n' '--- git stub log ---'
    cat "$work/git-log"
    failed=$((failed + 1))
}

accept() {
    local name=$1
    local value=$2
    local event=$3
    local ref=$4
    local expected_output=$5

    run_case "$value" "$event" "$ref"
    printf '%s' "$expected_output" > "$work/expected"
    if [[ $run_status -eq 0 ]] && cmp -s "$work/expected" "$work/output"; then
        pass "$name"
    else
        fail "$name"
    fi
}

reject() {
    local name=$1
    local value=$2
    local event=$3
    local ref=$4
    local expected_message=$5

    run_case "$value" "$event" "$ref"
    printf '::error::%s\n' "$expected_message" > "$work/expected"
    if [[ $run_status -eq 1 && ! -s $work/output ]] &&
        cmp -s "$work/expected" "$work/stdout"; then
        pass "$name"
    else
        fail "$name"
    fi
}

reject_before_lookup() {
    local name=$1
    local value=$2
    local event=$3
    local ref=$4
    local expected_message=$5

    run_case "$value" "$event" "$ref"
    printf '::error::%s\n' "$expected_message" > "$work/expected"
    if [[ $run_status -eq 1 && ! -s $work/output && ! -s $work/git-log ]] &&
        cmp -s "$work/expected" "$work/stdout"; then
        pass "$name"
    else
        fail "$name"
    fi
}

accept 'empty value on push from master' '' push "$M" ''
accept 'empty value on dispatch from another branch' '' "$D" refs/heads/integ/release-075 ''
accept 'valid latest-073-naming branch' docs/latest-073-naming "$D" "$M" $'ref=refs/heads/docs/latest-073-naming\n'
accept 'valid latest-0.7.3 branch' docs/latest-0.7.3 "$D" "$M" $'ref=refs/heads/docs/latest-0.7.3\n'

reject_before_lookup 'push event is refused' docs/latest-073-naming push "$M" "$event_message"
reject_before_lookup 'schedule event is refused' docs/latest-073-naming schedule "$M" "$event_message"
reject_before_lookup 'empty event is refused' docs/latest-073-naming '' "$M" "$event_message"

reject_before_lookup 'dispatch from release branch is refused' docs/latest-073-naming "$D" refs/heads/integ/release-075 "$master_message"
reject_before_lookup 'dispatch from latest branch is refused' docs/latest-073-naming "$D" refs/heads/docs/latest-073-naming "$master_message"
reject_before_lookup 'dispatch from master tag is refused' docs/latest-073-naming "$D" refs/tags/master "$master_message"
reject_before_lookup 'dispatch from empty ref is refused' docs/latest-073-naming "$D" '' "$master_message"

reject_before_lookup 'main name is refused' main "$D" "$M" "$name_message"
reject_before_lookup 'master name is refused' master "$D" "$M" "$name_message"
reject_before_lookup 'release branch name is refused' integ/release-075 "$D" "$M" "$name_message"
reject_before_lookup 'other docs branch is refused' docs/foo "$D" "$M" "$name_message"
reject_before_lookup 'empty suffix is refused' docs/latest- "$D" "$M" "$name_message"
reject_before_lookup 'uppercase suffix with shell text is refused' 'docs/latest-X; rm -rf /' "$D" "$M" "$name_message"
reject_before_lookup 'shell text after valid suffix is refused' 'docs/latest-1; rm -rf /' "$D" "$M" "$name_message"
# shellcheck disable=SC2016 # the literal text is the case under test
reject_before_lookup 'command substitution text is refused' 'docs/latest-$(id)' "$D" "$M" "$name_message"
reject_before_lookup 'parent path is refused' ../docs/latest-1 "$D" "$M" "$name_message"
reject_before_lookup 'full ref as value is refused' refs/heads/docs/latest-1 "$D" "$M" "$name_message"
reject_before_lookup 'suffix containing slash is refused' docs/latest-1/x "$D" "$M" "$name_message"
reject_before_lookup 'suffix beginning with hyphen is refused' docs/latest--1 "$D" "$M" "$name_message"
reject_before_lookup 'uppercase suffix is refused' docs/latest-A "$D" "$M" "$name_message"
reject_before_lookup 'glob character is refused' 'docs/latest-*' "$D" "$M" "$name_message"
reject_before_lookup 'leading space is refused' ' docs/latest-1' "$D" "$M" "$name_message"
reject_before_lookup 'single space is refused' ' ' "$D" "$M" "$name_message"
reject_before_lookup 'valid line followed by master is refused' $'docs/latest-1\nmaster' "$D" "$M" "$name_message"
reject_before_lookup 'master followed by valid line is refused' $'master\ndocs/latest-1' "$D" "$M" "$name_message"
reject_before_lookup 'trailing newline is refused' $'docs/latest-1\n' "$D" "$M" "$name_message"

reject 'missing origin branch is refused' docs/latest-missing "$D" "$M" "$existence_message"

printf '%d passed, %d failed\n' "$passed" "$failed"
if (( failed > 0 )); then
    exit 1
fi
