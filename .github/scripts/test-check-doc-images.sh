#!/usr/bin/env bash
set -uo pipefail
export LC_ALL=C

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
check_script=$script_dir/check-doc-images.sh
tmp=$(mktemp -d "${TMPDIR:-/tmp}/check-doc-images-test.XXXXXX") || exit 1
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

export GIT_CONFIG_GLOBAL=/dev/null
export GIT_CONFIG_NOSYSTEM=1
unset GIT_DIR GIT_WORK_TREE GIT_CONFIG_PARAMETERS

failures=0

new_repo() {
    local repo=$1
    mkdir -p "$repo/.github/scripts" "$repo/docs" || return 1
    cp "$check_script" "$repo/.github/scripts/check-doc-images.sh" || return 1
    chmod +x "$repo/.github/scripts/check-doc-images.sh" || return 1
    git -C "$repo" init -q || return 1
    git -C "$repo" config --local user.name "Doc Image Test" || return 1
    git -C "$repo" config --local user.email "doc-image-test@example.com" || return 1
    git -C "$repo" config --local --unset-all core.hooksPath >/dev/null 2>&1 || true
}

track_all() {
    git -C "$1" add . && git -C "$1" commit -qm "test fixture"
}

add_review() {
    local repo=$1
    local path=$2
    local note=$3
    local line
    line=$(cd "$repo" && .github/scripts/check-doc-images.sh --line "$path") || return 1
    line="${line%$'\t'TODO}"$'\t'"$note"
    printf '%s\n' "$line" >> "$repo/docs/images-reviewed.tsv"
}

require_fragment() {
    local output=$1
    local fragment=$2
    case "$output" in
        *"$fragment"*) return 0 ;;
        *)
            printf 'Expected fragment: %s\nOutput:\n%s\n' "$fragment" "$output" >&2
            return 1
            ;;
    esac
}

expect_success() {
    local repo=$1
    local fragment=$2
    local output
    local status
    output=$(cd "$repo" && .github/scripts/check-doc-images.sh 2>&1)
    status=$?
    if [ "$status" -ne 0 ]; then
        printf 'Expected exit 0, got %d\nOutput:\n%s\n' "$status" "$output" >&2
        return 1
    fi
    require_fragment "$output" "$fragment"
}

expect_refusal() {
    local repo=$1
    local fragment=$2
    local output
    local status
    output=$(cd "$repo" && .github/scripts/check-doc-images.sh 2>&1)
    status=$?
    if [ "$status" -ne 1 ]; then
        printf 'Expected exit 1, got %d\nOutput:\n%s\n' "$status" "$output" >&2
        return 1
    fi
    require_fragment "$output" "$fragment"
}

run_case() {
    local name=$1
    shift
    if "$@"; then
        printf 'ok - %s\n' "$name"
    else
        printf 'FAIL - %s\n' "$name"
        failures=$((failures + 1))
    fi
}

case_accepted() {
    local repo=$tmp/accepted
    new_repo "$repo" || return 1
    printf 'first image\n' > "$repo/docs/one.png"
    git -C "$repo" add docs/one.png || return 1
    add_review "$repo" docs/one.png "Checked for secrets and customer data" || return 1
    track_all "$repo" || return 1
    expect_success "$repo" "1 reviewed images, all unchanged."
}

case_space_and_uppercase() {
    local repo=$tmp/space-uppercase
    local path="docs/My Screenshot.PNG"
    new_repo "$repo" || return 1
    printf 'second image\n' > "$repo/$path"
    git -C "$repo" add -- "$path" || return 1
    add_review "$repo" "$path" "Checked at full size" || return 1
    track_all "$repo" || return 1
    expect_success "$repo" "1 reviewed images, all unchanged."
}

case_unlisted() {
    local repo=$tmp/unlisted
    new_repo "$repo" || return 1
    : > "$repo/docs/images-reviewed.tsv"
    printf 'new image\n' > "$repo/docs/new.png"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Covered file absent from review list: docs/new.png"
}

case_changed() {
    local repo=$tmp/changed
    new_repo "$repo" || return 1
    printf 'original\n' > "$repo/docs/changed.png"
    git -C "$repo" add docs/changed.png || return 1
    add_review "$repo" docs/changed.png "Checked original content" || return 1
    track_all "$repo" || return 1
    printf 'replacement\n' > "$repo/docs/changed.png"
    git -C "$repo" add docs/changed.png || return 1
    expect_refusal "$repo" "Image changed since review: docs/changed.png"
}

case_removed() {
    local repo=$tmp/removed
    new_repo "$repo" || return 1
    printf 'removed image\n' > "$repo/docs/removed.png"
    git -C "$repo" add docs/removed.png || return 1
    add_review "$repo" docs/removed.png "Checked before removal" || return 1
    track_all "$repo" || return 1
    git -C "$repo" rm -q docs/removed.png || return 1
    expect_refusal "$repo" "Reviewed path is no longer tracked: docs/removed.png"
}

case_duplicate() {
    local repo=$tmp/duplicate
    local line
    new_repo "$repo" || return 1
    printf 'duplicate image\n' > "$repo/docs/duplicate.png"
    git -C "$repo" add docs/duplicate.png || return 1
    add_review "$repo" docs/duplicate.png "Checked once" || return 1
    line=$(tail -n 1 "$repo/docs/images-reviewed.tsv") || return 1
    printf '%s\n' "$line" >> "$repo/docs/images-reviewed.tsv"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Path listed twice: docs/duplicate.png"
}

case_malformed_sha() {
    local repo=$tmp/malformed-sha
    new_repo "$repo" || return 1
    printf 'image\n' > "$repo/docs/bad.png"
    printf 'not-a-sha\\tdocs/bad.png\\t2024-01-01\\tChecked\n' > "$repo/docs/images-reviewed.tsv"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Malformed docs/images-reviewed.tsv line 1"
}

case_todo_note() {
    local repo=$tmp/todo-note
    local line
    new_repo "$repo" || return 1
    printf 'image\n' > "$repo/docs/todo.png"
    git -C "$repo" add docs/todo.png || return 1
    line=$(cd "$repo" && .github/scripts/check-doc-images.sh --line docs/todo.png) || return 1
    printf '%s\n' "$line" > "$repo/docs/images-reviewed.tsv"
    track_all "$repo" || return 1
    expect_refusal "$repo" "TODO note must be replaced"
}

case_missing_list() {
    local repo=$tmp/missing-list
    new_repo "$repo" || return 1
    printf 'image\n' > "$repo/docs/missing.png"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Review list missing: docs/images-reviewed.tsv"
}

case_plain_svg() {
    local repo=$tmp/plain-svg
    new_repo "$repo" || return 1
    : > "$repo/docs/images-reviewed.tsv"
    printf '<svg xmlns="http://www.w3.org/2000/svg"></svg>\n' > "$repo/docs/vector.svg"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Covered file absent from review list: docs/vector.svg" || return 1
    add_review "$repo" docs/vector.svg "Checked" || return 1
    track_all "$repo" || return 1
    expect_success "$repo" "1 reviewed images, all unchanged."
}

case_svg_with_picture() {
    local repo=$tmp/svg-with-picture
    new_repo "$repo" || return 1
    : > "$repo/docs/images-reviewed.tsv"
    printf '<svg xmlns="http://www.w3.org/2000/svg"><image href="data:image/png;base64,AAAA"/><!--' > "$repo/docs/picture.svg"
    printf '%200001s' '' >> "$repo/docs/picture.svg"
    printf -- '--></svg>\n' >> "$repo/docs/picture.svg"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Covered file absent from review list: docs/picture.svg" || return 1
    add_review "$repo" docs/picture.svg "Checked embedded picture" || return 1
    track_all "$repo" || return 1
    expect_success "$repo" "1 reviewed images, all unchanged."
}

case_svg_upper_case_data() {
    local repo=$tmp/svg-upper-case-data
    new_repo "$repo" || return 1
    : > "$repo/docs/images-reviewed.tsv"
    printf '<svg xmlns="http://www.w3.org/2000/svg">DATA:image/png</svg>\n' > "$repo/docs/LOGO.SVG"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Covered file absent from review list: docs/LOGO.SVG"
}

case_svgz() {
    local repo=$tmp/svgz
    new_repo "$repo" || return 1
    : > "$repo/docs/images-reviewed.tsv"
    printf 'compressed svg\n' > "$repo/docs/logo.svgz"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Covered file absent from review list: docs/logo.svgz"
}

case_unknown_binary() {
    local repo=$tmp/unknown-binary
    new_repo "$repo" || return 1
    : > "$repo/docs/images-reviewed.tsv"
    printf 'binary\0data\n' > "$repo/docs/picture.bin"
    printf 'binary\0data\n' > "$repo/docs/picture"
    printf 'plain text\n' > "$repo/docs/notes.txt"
    : > "$repo/docs/.gitkeep"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Covered file absent from review list: docs/picture.bin" || return 1
    rm -f "$repo/docs/picture.bin" && track_all "$repo" || return 1
    expect_refusal "$repo" "Covered file absent from review list: docs/picture" || return 1
    rm -f "$repo/docs/picture" || return 1
    track_all "$repo" || return 1
    expect_success "$repo" "0 reviewed images, all unchanged."
}

case_line_output_accepted() {
    local repo=$tmp/line-output
    local line
    new_repo "$repo" || return 1
    printf 'image\n' > "$repo/docs/line.png"
    git -C "$repo" add docs/line.png || return 1
    line=$(cd "$repo" && .github/scripts/check-doc-images.sh --line docs/line.png) || return 1
    case "$line" in
        *$'\t'TODO) ;;
        *) printf '--line did not emit the literal TODO note\n' >&2; return 1 ;;
    esac
    line="${line%$'\t'TODO}"$'\t'"Reviewed identifiers and host names"
    printf '%s\n' "$line" > "$repo/docs/images-reviewed.tsv"
    track_all "$repo" || return 1
    expect_success "$repo" "1 reviewed images, all unchanged."
}

case_line_unknown() {
    local repo=$tmp/line-unknown
    local output
    local status
    new_repo "$repo" || return 1
    output=$(cd "$repo" && .github/scripts/check-doc-images.sh --line docs/unknown.png 2>&1)
    status=$?
    if [ "$status" -ne 2 ]; then
        printf 'Expected --line exit 2, got %d\nOutput:\n%s\n' "$status" "$output" >&2
        return 1
    fi
    require_fragment "$output" "Not a covered tracked file: docs/unknown.png"
}

case_outside_docs() {
    local repo=$tmp/outside-docs
    new_repo "$repo" || return 1
    mkdir -p "$repo/assets" || return 1
    : > "$repo/docs/images-reviewed.tsv"
    printf 'outside image\n' > "$repo/assets/outside.webp"
    track_all "$repo" || return 1
    expect_refusal "$repo" "Covered file absent from review list: assets/outside.webp"
}

case_several_errors() {
    local repo=$tmp/several-errors
    local output
    local status
    new_repo "$repo" || return 1
    printf 'original\n' > "$repo/docs/changed.png"
    printf 'removed\n' > "$repo/docs/removed.png"
    git -C "$repo" add docs/changed.png docs/removed.png || return 1
    add_review "$repo" docs/changed.png "Checked original" || return 1
    add_review "$repo" docs/removed.png "Checked before removal" || return 1
    track_all "$repo" || return 1

    printf 'replacement\n' > "$repo/docs/changed.png"
    git -C "$repo" add docs/changed.png || return 1
    git -C "$repo" rm -q docs/removed.png || return 1
    printf 'unlisted\n' > "$repo/docs/unlisted.png"
    git -C "$repo" add docs/unlisted.png || return 1
    printf 'bad\\tline\n' >> "$repo/docs/images-reviewed.tsv"

    output=$(cd "$repo" && .github/scripts/check-doc-images.sh 2>&1)
    status=$?
    if [ "$status" -ne 1 ]; then
        printf 'Expected exit 1, got %d\nOutput:\n%s\n' "$status" "$output" >&2
        return 1
    fi
    require_fragment "$output" "Image changed since review: docs/changed.png" || return 1
    require_fragment "$output" "Covered file absent from review list: docs/unlisted.png" || return 1
    require_fragment "$output" "Reviewed path is no longer tracked: docs/removed.png" || return 1
    require_fragment "$output" "Malformed docs/images-reviewed.tsv line 3"
}

run_case "accepted case" case_accepted
run_case "space in path and upper-case extension" case_space_and_uppercase
run_case "new image unlisted" case_unlisted
run_case "changed image" case_changed
run_case "removed image still listed" case_removed
run_case "duplicate review entry" case_duplicate
run_case "malformed sha" case_malformed_sha
run_case "TODO note" case_todo_note
run_case "missing list" case_missing_list
run_case "plain svg" case_plain_svg
run_case "svg holding a picture" case_svg_with_picture
run_case "svg holding upper-case data" case_svg_upper_case_data
run_case "svgz" case_svgz
run_case "binary of unknown type or without extension under docs" case_unknown_binary
run_case "--line output accepted after replacing TODO" case_line_output_accepted
run_case "--line unknown file exits 2" case_line_unknown
run_case "image outside docs is covered" case_outside_docs
run_case "several errors reported in one run" case_several_errors

if [ "$failures" -ne 0 ]; then
    printf '%d test case(s) failed.\n' "$failures" >&2
    exit 1
fi
exit 0
