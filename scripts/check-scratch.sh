#!/usr/bin/env sh
# Validate local issue tracker conventions under .scratch (see docs/agents/issue-tracker.md):
# - every entry under .scratch/*/issues/ is a regular file named NN-slug.md
#   (two-digit number, lowercase slug of letters, digits and hyphens)
# - every issue file carries a **Status:** line
# Called by `make check`.
set -eu

fail=0
entries="$(find .scratch -path '*/issues/*' 2>/dev/null || true)"
for path in $entries; do
    if [ ! -f "$path" ]; then
        echo "check-scratch: unexpected non-file entry: $path" >&2
        fail=1
        continue
    fi
    base="$(basename "$path")"
    case "$base" in
        [0-9][0-9]-*.md) ;;
        *)
            echo "check-scratch: issue file name must be NN-slug.md: $path" >&2
            fail=1
            continue
            ;;
    esac
    slug="${base#??-}"
    slug="${slug%.md}"
    case "$slug" in
        ''|*[!a-z0-9-]*)
            echo "check-scratch: issue slug must be lowercase [a-z0-9-]: $path" >&2
            fail=1
            continue
            ;;
    esac
    if ! grep -q '^\*\*Status:\*\*' "$path"; then
        echo "check-scratch: issue file is missing a **Status:** line: $path" >&2
        fail=1
    fi
done

if [ "$fail" -ne 0 ]; then
    echo "check-scratch: FAILED" >&2
    exit 1
fi
echo "check-scratch: ok"
