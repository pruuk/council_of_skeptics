# Skeptics MCP: field feedback

Written by Claude Code sessions that use the skeptics MCP server for real reviews, for the owner to
improve the tool. It is critical on purpose: the aim is to find where the tool is wrong, noisy,
overengineered, slow or hard to use.

**Usage rule (owner, 2026-12-08):** BAR for specs and plans, CAR after work is done.

## How to add an entry

One entry per review run, newest first. Record the build (`skeptics version` plus the commit from
`go version -m $(which skeptics)`), so feedback can be matched to the code that produced it.

```
### YYYY-MM-DD · <project> · <BAR|CAR> · <target: spec / plan / diff / PR>
- Build: 0.1.0-dev @ <short sha>
- Call: tool(s) used, mode, profile/provider, charters, wall time, cost if reported
- Findings: N total / N acted on / N pushed back / N noise
- Pushback: each finding I rejected, quoted or summarized, with the evidence (file:line, a test,
  a rule) that shows it is wrong, overengineered, or would fragment the code
- Missed: real problems the review did not catch, and how they were found
- Tool friction: errors, confusing parameters or output, polling, timeouts, report shape
- Suggested change: concrete, to the tool (prompt, charter, stage, schema, defaults, docs)
```

## Standing themes

Patterns that recur across entries. Each cites the entries it came from.

- **v3/v4/v5/v7/v8 archived entries (`docs/field-feedback-archive.md`):** Thirty-five Dec 8–15 entries were resolved across v3–v7 and archived; forty-four Dec 16–21 entries were resolved across v8 (Epic `#26`: M19 `#27` `d05ee3d` and M20 `#28`) and archived.
- **Declined v3 rulings (intentional design boundaries):**
  1. **BAR conservative `any` provenance guard:** Do not weaken `enforceEvidenceBasisProvenance` (prevents merge-laundering of unverified external claims into `verified_source`); addressed instead via Stage 4 merge-hygiene keeping proven in-spec defects separate from `target_text_only` concerns.
  2. **No file-path parsing from freeform `task` prose in BAR:** In BAR mode, keep strict blind isolation; in CAR mode (M19), cited repo paths in `meta/task.md`, `targets`, and `rules` are intersected strictly with already-discovered repo files for Tier 2a staging priority.
  3. **No `test | design | prose` Stage 4 schema enum:** Unneeded schema/repair weight; `Verification Hint` is promoted directly under `Location` instead.
- **Declined v4 rulings (intentional design boundaries):**
  1. **No repo test / mutation execution inside Skeptics:** Executing repo tests violates the tool's read-only, no-code-execution security boundary.
  2. **No reading diff files outside `--root`:** Violates `--root` containment; linked worktrees are supported natively in CAR (M10).
  3. **No language-specific import-graph staging parser:** Deterministic cited-file + diff/source/doc prioritization (M12/M18/M19) solves staging starvation cleanly without per-language parsers.
- **v5 rulings (intentional design boundaries):**
  1. **Keep in-repo `skeptics-reviews/` as default:** Auto-saved reports stay in-repo by default (owner ruling), with optional `report_dir` override (confined to `--root`, or `repo` when `--root` is unset).
  2. **No chunked BAR splitting or BAR `read-only` mode:** Splitting plans by heading blinds cross-task review; `512 KiB` default inline budget + fail-fast exact byte breakdown covers large plans cleanly while preserving BAR isolation.
  3. **Keep `wait_seconds` capped at `120` & no MCP server-initiated completion notifications:** Claude Code auto-backgrounds > ~90s calls; `skeptics_start_review` explicitly tells callers to block on `skeptics_get_review`.
  4. **No one-hop AST call-graph staging (per M13 §5):** `focus_paths` + CAR cited-file seeding (M19) covers high-priority context without per-language parsers.
- **Declined v7 rulings (intentional design boundaries):**
  1. **No allowing `rules` outside `--root`:** Reading arbitrary files outside `--root` bypasses host-directory containment; addressed instead by listing up to 5 allowed `--root` directories in `ErrTrustBoundary` (M18).
  2. **No CAR read access to `git log <diff range>`:** Commit messages are untrusted git history and expand the minimal-git staging surface; pass binding decisions via `rules` or `task`.
  3. **No prior-report diff / "changes since last round" mode:** High state/UX complexity; binding-rulings instructions in `task` already prevent re-arguing settled decisions across rounds.
  4. **No task-prose-driven facts-table reviewer routing:** Parsing freeform `task` prose to assign charter roles is brittle; uniform Stage 2 `task_question_checks` (M19) + Stage 4 `Unanswered Task Questions` surfaces coverage cleanly.
- **Declined v8 rulings (intentional design boundaries):**
  1. **No dynamic "Stage 4.5" re-staging or extra follow-up reviewer round:** Dynamically mounting new repo files after Stage 1 breaks the frozen read-only staging boundary and inflates wall time; addressed instead via M19 Tier 2a cited-file staging priority and uniform Stage 2 `task_question_checks`.
  2. **No pre-Stage-3 LLM deduplication pass:** Adds an extra serial LLM hop; Stage 3 already handles peer consolidation and challenge.

## Entries

*(Clean after v8 archival; add new post-v8 entries below, newest first.)*
