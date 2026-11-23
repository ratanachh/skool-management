#!/usr/bin/env bash
# Precheck for the "Nightly tests" automation.
# exit 0 = origin/develop has a commit the last nightly run did not test.
# exit 1 = nothing new on develop (or it cannot be read): skip.
cd "$(dirname "$0")/.." || exit 1
mkdir -p .team-state
git fetch -q origin develop 2>/dev/null || exit 1
head="$(git rev-parse -q --verify origin/develop)" || exit 1
last=".team-state/nightly-last-sha"
[ -f "$last" ] && [ "$(cat "$last")" = "$head" ] && exit 1
printf '%s\n' "$head" > "$last"
exit 0
