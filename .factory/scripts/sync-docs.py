#!/usr/bin/env python3
"""Bring the factory docs up to date with what is merged into develop.

Reads merged PRs (base develop) from GitHub, finds the factory/backlog id of each
(branch name first, then PR title), and for every id that still has an open row:
  - .factory/RELEASE_BOARD.md: removes the row from P0/Wave tables, adds it to the
    Done table (| ID | #PR | `sha` |), refreshes the develop snapshot SHA and puts the
    "develop green" placeholder back when the P0 table is empty;
  - .factory/TASKS.md: in the "## <ID> —" section ticks every "- [ ]" and adds a
    "- **Status**: 🟢 MERGED_DEV #PR (`sha`)" line;
  - .factory/MILESTONES.md: ticks a "- [ ] ... MERGED_DEV (A, B, C)" exit line once
    every id in its parentheses is in Done.
Idempotent: running it twice changes nothing the second time.

Usage: sync-docs.py [--check] [--limit N]
  --check   change nothing; exit 1 and list what is out of date (use on take-over).
"""
import json
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(subprocess.check_output(["git", "rev-parse", "--show-toplevel"], text=True).strip())
BOARD = ROOT / ".factory/RELEASE_BOARD.md"
TASKS = ROOT / ".factory/TASKS.md"
MILES = ROOT / ".factory/MILESTONES.md"
ID_RE = re.compile(r"\b(W\d+-\d+|FU-I2-\d+|INC\d+-\d+|P0-[A-Z0-9]+(?:-[A-Z0-9]+)*)\b")
P0_PLACEHOLDER = "| — | | | | develop green | | |"


def sh(*args):
    return subprocess.check_output(args, text=True).strip()


def ids_for(pr):
    found = []
    branch = pr["headRefName"].split("/", 1)[-1].upper()
    m = re.match(r"(W\d+-\d+|FU-I2-\d+|INC\d+-\d+|P0-[A-Z0-9]+(?:-[A-Z0-9]+)*?)(?=-[A-Z]|$)", branch)
    if m:
        found.append(m.group(1))
    found += [i for i in ID_RE.findall(pr["title"]) if i not in found]
    return found


def row_re(item_id):
    return re.compile(r"^\| " + re.escape(item_id) + r"(?=[ |])")


def main():
    check = "--check" in sys.argv
    limit = sys.argv[sys.argv.index("--limit") + 1] if "--limit" in sys.argv else "40"
    prs = json.loads(sh("gh", "pr", "list", "--base", "develop", "--state", "merged", "--limit", limit,
                        "--json", "number,title,headRefName,mergeCommit,mergedAt"))
    subprocess.run(["git", "fetch", "-q", "origin", "develop"], check=False)
    develop = sh("git", "rev-parse", "--short=7", "origin/develop")

    board = BOARD.read_text()
    tasks = TASKS.read_text()
    miles = MILES.read_text()
    changes = []

    lines = board.split("\n")
    done_ids = {m.group(1) for m in re.finditer(r"^\| (\S+) \| #\d+ \| `", board, re.M)}
    in_done = False
    done_end = None
    for i, line in enumerate(lines):
        if line.startswith("## Done"):
            in_done = True
        elif line.startswith("## "):
            in_done = False
        if in_done and line.startswith("| ") and not line.startswith("| ID") and not line.startswith("|---"):
            done_end = i

    for pr in sorted(prs, key=lambda p: p["mergedAt"]):
        sha = (pr.get("mergeCommit") or {}).get("oid", "")[:7]
        for item in ids_for(pr):
            rr = row_re(item)
            open_rows = [i for i, l in enumerate(lines) if rr.match(l) and not re.match(r"^\| \S+ \| #\d+ \| `", l)]
            if not open_rows and item not in done_ids:
                continue  # id not tracked on this board
            for i in reversed(open_rows):
                changes.append(f"board: close row {item} (#{pr['number']})")
                del lines[i]
                if done_end is not None and i < done_end:
                    done_end -= 1
            if item not in done_ids:
                entry = f"| {item} | #{pr['number']} | `{sha}` |"
                if done_end is None:
                    lines += ["", "## Done (this board)", "| ID | PR | Merged at |", "|---|---|---|", entry]
                    done_end = len(lines) - 1
                else:
                    lines.insert(done_end + 1, entry)
                    done_end += 1
                done_ids.add(item)
                changes.append(f"board: Done += {item} #{pr['number']} {sha}")
            # TASKS.md section
            sec = re.compile(r"^## " + re.escape(item) + r" — .*?(?=^## |\Z)", re.M | re.S)
            m = sec.search(tasks)
            if m and "MERGED_DEV" not in m.group(0):
                body = m.group(0).replace("- [ ]", "- [x]")
                head, _, rest = body.partition("\n")
                body = f"{head}\n- **Status**: 🟢 MERGED_DEV #{pr['number']} (`{sha}`)\n{rest}"
                tasks = tasks[:m.start()] + body + tasks[m.end():]
                changes.append(f"tasks: {item} ticked + MERGED_DEV")

    board = "\n".join(lines)
    # P0 placeholder back when the P0 table has no rows
    p0 = re.search(r"(## P0 Active Fixes.*?\n\|---[^\n]*\n)(.*?)(?=\n\n|\n## )", board, re.S)
    if p0 and not p0.group(2).strip():
        board = board[:p0.end(1)] + P0_PLACEHOLDER + board[p0.end(1):]
        changes.append("board: P0 table empty → placeholder")
    new_board = re.sub(r"Snapshot of develop: `[0-9a-f]+`", f"Snapshot of develop: `{develop}`", board)
    if new_board != board:
        changes.append(f"board: develop snapshot → {develop}")
    board = new_board

    def tick(m):
        listed = ID_RE.findall(m.group(0))
        if listed and all(i in done_ids for i in listed):
            changes.append(f"milestones: ticked ({', '.join(listed)})")
            return m.group(0).replace("- [ ]", "- [x]", 1)
        return m.group(0)
    miles = re.sub(r"^- \[ \].*MERGED_DEV \([^)]*\).*$", tick, miles, flags=re.M)

    if not changes:
        print(f"docs up to date with develop {develop}")
        return 0
    for c in changes:
        print(("OUT OF DATE: " if check else "") + c)
    if check:
        return 1
    BOARD.write_text(board)
    TASKS.write_text(tasks)
    MILES.write_text(miles)
    print("Manual still: status words of open rows, Depends On (✅), milestone lines without an id list, "
          "docs/ops/coordinator-handover.md LIVE STATE.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
