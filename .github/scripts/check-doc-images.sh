#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

list_file=docs/images-reviewed.tsv
errors=0

error() {
    printf '::error::%s\n' "$1"
    errors=$((errors + 1))
}

print_help() {
    cat <<'EOF'
Help: open each image at full size and look for keys, tokens, URLs with keys, hosts, user and customer names, addresses, licence data, and other products installed on the machine.
Record it with `.github/scripts/check-doc-images.sh --line <path>`; paste the printed line into docs/images-reviewed.tsv.
The printed line has today's date and the literal note TODO; replace TODO with what you checked.
EOF
}

is_covered() {
    local ext
    case "$1" in
        *.*) ;;
        *) return 1 ;;
    esac
    ext=${1##*.}
    ext=$(printf '%s' "$ext" | tr '[:upper:]' '[:lower:]')
    case "$ext" in
        webp|png|apng|jpg|jpeg|jfif|heic|heif|gif|bmp|tif|tiff|avif|ico|pdf|mp4|webm|svgz) return 0 ;;
        svg) git grep --cached -qiE 'data:|<image' -- ":(literal)$1" ;;
        *) [[ "$1" == docs/* && -n "$(git ls-files --eol -- ":(literal)$1" | grep '^i/-text')" ]] ;;
    esac
}

hash_blob() {
    if command -v sha256sum >/dev/null 2>&1; then
        git cat-file blob ":$1" | sha256sum | awk '{print $1}'
    else
        git cat-file blob ":$1" | shasum -a 256 | awk '{print $1}'
    fi
}

if [ "${1:-}" = "--line" ] && [ "$#" -ne 2 ]; then
    printf 'Usage: %s --line <path>\n' "$0" >&2
    exit 2
fi
if [ "$#" -ne 0 ] && [ "${1:-}" != "--line" ]; then
    printf 'Usage: %s [--line <path>]\n' "$0" >&2
    exit 2
fi

cd "$(git rev-parse --show-toplevel)"

if [ "${1:-}" = "--line" ]; then
    path=$2
    if ! is_covered "$path" || ! git ls-files --error-unmatch -- "$path" >/dev/null 2>&1; then
        printf 'Not a covered tracked file: %s\n' "$path" >&2
        exit 2
    fi
    printf '%s\t%s\t%s\tTODO\n' "$(hash_blob "$path")" "$path" "$(date +%F)"
    exit 0
fi

if [ ! -f "$list_file" ]; then
    error "Review list missing: $list_file"
    print_help
    exit 1
fi

malformed() {
    error "Malformed $list_file line $1: $2"
}

review_paths=()
review_shas=()
line_no=0
while IFS= read -r line || [ -n "$line" ]; do
    line_no=$((line_no + 1))
    case "$line" in
        ''|'#'*) continue ;;
    esac

    if [[ "$line" != *$'\t'* ]]; then
        malformed "$line_no" "missing fields"
        continue
    fi
    sha=${line%%$'\t'*}
    rest=${line#*$'\t'}
    if [[ "$rest" != *$'\t'* ]]; then
        malformed "$line_no" "missing fields"
        continue
    fi
    path=${rest%%$'\t'*}
    rest=${rest#*$'\t'}
    if [[ "$rest" != *$'\t'* ]]; then
        malformed "$line_no" "missing fields"
        continue
    fi
    review_date=${rest%%$'\t'*}
    note=${rest#*$'\t'}

    if [[ "$note" == *$'\t'* ]]; then
        malformed "$line_no" "wrong number of fields"
        continue
    elif [ "${#sha}" -ne 64 ] || [[ "$sha" == *[!0-9a-f]* ]]; then
        malformed "$line_no" "sha256 must be 64 lowercase hexadecimal characters"
        continue
    elif [ -z "$path" ] || [ -z "$review_date" ] || [ -z "$note" ]; then
        malformed "$line_no" "missing field or empty note"
        continue
    elif [[ ! "$review_date" =~ ^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]$ ]]; then
        malformed "$line_no" "date must have shape YYYY-MM-DD"
        continue
    elif [ "$note" = "TODO" ]; then
        malformed "$line_no" "TODO note must be replaced with what was checked"
        continue
    fi

    duplicate=0
    for ((i = 0; i < ${#review_paths[@]}; i++)); do
        if [ "${review_paths[$i]}" = "$path" ]; then
            error "Path listed twice: $path (line $line_no)"
            duplicate=1
            break
        fi
    done
    if [ "$duplicate" -eq 1 ]; then
        continue
    fi

    review_paths+=("$path")
    review_shas+=("$sha")
    if ! git ls-files --error-unmatch -- "$path" >/dev/null 2>&1; then
        error "Reviewed path is no longer tracked: $path (line $line_no)"
    fi
done < "$list_file"

reviewed=0
while IFS= read -r -d '' path; do
    if ! is_covered "$path"; then
        continue
    fi
    reviewed=$((reviewed + 1))

    found=-1
    for ((i = 0; i < ${#review_paths[@]}; i++)); do
        if [ "${review_paths[$i]}" = "$path" ]; then
            found=$i
            break
        fi
    done
    if [ "$found" -lt 0 ]; then
        error "Covered file absent from review list: $path"
        continue
    fi

    actual=$(hash_blob "$path")
    if [ "$actual" != "${review_shas[$found]}" ]; then
        error "Image changed since review: $path"
    fi
done < <(git ls-files -z)

if [ "$errors" -gt 0 ]; then
    print_help
    exit 1
fi

printf '%d reviewed images, all unchanged.\n' "$reviewed"
exit 0
