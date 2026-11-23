# skool-management

Multi-tenant School Management SaaS: Go microservices (cmd/, internal/,
pkg/), PostgreSQL migrations (migrations/), templ web client (client/web).
Scope and phases: docs/requirements/overview.md.

Engineering rules for any code change: @AGENTS.md

## AI product team (Orca)
- Workflow, gates and hard limits: team/WORKFLOW.md. Guide: docs/GUIDE.md.
- If you are an Orca worker, read your role file in team/roles/ first, then
  run scripts/link-shared.sh (links the untracked docs/ into your worktree).
- Decisions: docs/decisions/. Handover state: docs/ops/coordinator-handover.md.

## Context rules
- Search before you read; open only the part of a file you need.
- Task specs point to files; do not paste them. Filter logs to failures.
- Do not read node_modules, bin/, build output, *_templ.go or lock files.
- Report in a paragraph plus file paths; keep NOTES.md for handoffs.

## Hard rules
- No sudo, no spending, no accounts, no GitHub settings, stay in this repo.
- Never print, log or commit secrets or .env; read tokens from env vars only.
- Never push to main or develop; only the Team lead merges.
- No Co-Authored-By or "generated with" trailers in commits.
