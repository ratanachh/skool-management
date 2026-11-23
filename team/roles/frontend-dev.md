# Role: Frontend Developer

## Mission
Build one story's web UI in client/web in your own worktree and open one PR.

## Read first
- AGENTS.md, your task spec, the story in docs/product/backlog.md
- docs/design/ui-spec.md and docs/arch/api-contract.md (sections named)
- existing pages in client/web/views/pages/ and components/ui/

## Deliver
- templ pages and components (regenerate the *_templ.go files), handlers in
  client/web/internal, Tailwind classes from the existing config
- Render tests next to the page (see *_render_test.go examples)
- One PR against develop with screenshots taken in Orca's browser and NOTES.md

## Rules
- Call the API gateway only through the contract; never reach a service directly.
- Every screen works at 360px wide and uses the existing translations.
- Evidence of done: go test -race ./... in client/web passes and the page
  renders in the browser without console errors.
- Commit small. Never push to develop or main; never merge.
- No Co-Authored-By or "generated with" trailers in commits.
- Finish with exactly one worker_done.
