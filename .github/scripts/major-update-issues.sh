#!/usr/bin/env bash
set -euo pipefail

majors=$1
label=major-update
prefix="Major update available: "

gh label create "$label" --color FBCA04 \
    --description "A dependency has a newer major version" --force >/dev/null

gh issue list --label "$label" --state open --limit 200 --json number,title > open.json

while IFS= read -r line; do
    [ -n "$line" ] || continue
    path=$(jq -r '.Module.Path' <<<"$line")
    current=$(jq -r '.Module.Version' <<<"$line")
    next_path=$(jq -r '.Latest.Path' <<<"$line")
    next=$(jq -r '.Latest.Version' <<<"$line")
    title="$prefix$path"
    body=$(printf '`%s` %s → `%s` %s (as of %s)' "$path" "$current" "$next_path" "$next" "$(date -u +%F)")

    number=$(jq -r --arg t "$title" '.[] | select(.title == $t) | .number' open.json)
    if [ -z "$number" ]; then
        gh issue create --title "$title" --label "$label" --body "$body"
    elif ! gh issue view "$number" --json body,comments \
            --jq '[.body, .comments[].body] | last' | grep -qF "$next_path\` $next"; then
        gh issue comment "$number" --body "$body"
    fi
done < "$majors"

jq -r '.[] | "\(.number)\t\(.title)"' open.json | while IFS=$'\t' read -r number title; do
    path=${title#"$prefix"}
    if ! jq -e --arg p "$path" 'select(.Module.Path == $p)' "$majors" >/dev/null 2>&1; then
        gh issue close "$number" --comment "No newer major version of \`$path\` as of $(date -u +%F)."
    fi
done

