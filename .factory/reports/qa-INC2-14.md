# QA report: INC2-14 live Compose smoke (series 2026-12-15)

VERDICT: PASS

- Code under test: develop `43f0fb7` (#178 healthchecks on 127.0.0.1; includes FU-I2-21 `bbbc9fb` and #177). Harness at branch commit `48a0a20`, with `scripts/compose-smoke/` only and no production code. PR #176.
- Result: 10 of 10 consecutive cold starts, `inc2smoke-1` to `inc2smoke-10`, all at the one SHA. They ran one after another, each on 4 new empty volumes with one `up -d`, then `down -v`.
- Every run met all of these:
  - pre-up config safety passed (no `skool_` container_name, only host port 18790, no `deployments_*` volume, every bind mount inside the worktree);
  - bootstrap exited 0 with no warning line;
  - 16/16 services were up and healthy, and both init containers exited 0;
  - all 4 calls were proven.
- How a call is proven: the receiving service's access log has a new 200 line for the internal endpoint, from the calling container's IP. The four calls:
  - auth -> tenant: `/internal/tenant/status`, from login;
  - tenant -> member: `/internal/students`, from billing usage;
  - notification -> tenant: `/internal/tenant/status`, from the admission event's school gate, and the announcement was listed;
  - auth -> member: `/internal/guardians/verify-claim`, from parent registration, with no "Could not verify" warning.
- The attempt before this series stopped at its run 1: the stack was healthy and call 1 passed, then call 2 got a 403. This was a harness bug: billing usage is super-admin only and the script sent the school admin. It was fixed in `48a0a20`, calls 3 and 4 were checked the same way, and the count restarted at 1. The stack did not fail.
- Safety: the owner's `skool_*` containers and `deployments_*` volumes were identical before and after, and networks were identical. Leftovers: none.
- Evidence: `docs/qa/smoke-compose-inc2.md`. AC1 to AC3 are met. AC4 (FU-W7-6 marked Done with the evidence path) is for the PO or Team lead.
