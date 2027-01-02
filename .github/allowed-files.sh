#!/usr/bin/env bash
# Refuses files that editors and coding agents run or obey as soon as someone opens this folder: hooks, tasks, rules.
# Attacks plant them, such as https://www.air.security/blog-posts/ai-hulud. So every path with a name that starts with
# a dot must be listed here, and a new one is a line for a person to review. tests/github holds the tests.
set -euo pipefail

refused=$(git -c core.quotePath=off ls-files --stage | awk -F '\t' '
  BEGIN { allowed = "^(\\.gitignore|\\.claude/skills/[a-z0-9-]+/SKILL\\.md|\\.github/(CODEOWNERS|ISSUE_TEMPLATE/(config\\.yml|decision\\.md|problem\\.md|work\\.md)|allowed-files\\.sh|dependabot\\.yml|pull_request_template\\.md|workflows/(checks|codeql|fuzz|images|vulnerabilities)\\.yaml))$" }
  $1 ~ /^120000/                       { print $2 ": a symbolic link"; next }
  $1 ~ /^160000/                       { print $2 ": a submodule"; next }
  $2 ~ /^"/                            { print $2 ": a name with control characters, quotes or backslashes"; next }
  tolower($2) ~ /(^|\/)opencode\.jsonc?$/ { print $2 ": settings for a coding agent"; next }
  $2 ~ /(^|\/)\./ && $2 !~ allowed     { print $2 ": not in the list of allowed files" }
')
if [ -n "$refused" ]; then
  printf 'Refused. If a file belongs here, add it to .github/allowed-files.sh, and say why in the pull request:\n%s\n' "$refused"
  exit 1
fi
echo "ok: no file here runs when the folder is opened, as far as the names show"
