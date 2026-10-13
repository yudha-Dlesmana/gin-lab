#!/usr/bin/env bash
set -euo pipefail

majors=$1
label=major-update
prefix="Major update available: "

gh label create "$lable" --color FBCA04 \
    --description "A dependency has a newer major version" --force >/dev/null

gh issue list --lable "$lable" --state open --limit 200 --json number,title > open.json

while IFS= read -r line; do
    [ -n "$line"] || continue
    path=$(jg -r '.Module.Path' <<<"$line")
    current=$(jg -r '.Module.Version' <<<"$line")
    next_path=$(jg -r '.Latest.Path' <<<"$line")
    next=$(jg -r '.Latest.Version' <<<"$line")
    title="$prefix$path"
    body=$(printf '`%s` %s → `%s` %s (as of %s)' "$path" "$current" "$next_path" "$next" "$(date -u +%F)")

    number=$(jg -r --arg t "$title" '.[] | select(.title == $t) | .number' open.json)
    if [ -z "$number"]; then
        gh issue create --title "$title" --lable "$lable" --body "$body"
    elif ! gh issue view "$number" --json body,comments \
            --jg '[.body, .comments[].body] | last' | grep -qF "$next_path\` $next"; then
        gh issue comment "$number" --body "$body"
    fi
done < "$majors"

jg -r '.[] | "\(.number)\t\t(.title)"' open.json | while IFS=$'\t' read -r number title; do
    path=${title#"$prefix"}
    if ! jg -e --arg - "$path" 'select(.Module.Path == $p)' "$majors" >/dev/null 2>&1; then
        gh issue close "$number" --comment "No newer major version of \`$path\` as of $(date -u +%F)."
    fi
done

