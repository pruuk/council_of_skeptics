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

- **v3/v4/v5 archived entries (`docs/field-feedback-archive.md`):** Twenty-four Dec 8–10 entries were resolved in v3 (M10 `7ae3db1`, M11 `9078890`), v4 (M12 `401adfa`), and v5 (M13 `5874810`, M14 `#19`) and archived.
- **Declined v3 rulings (intentional design boundaries):**
  1. **BAR conservative `any` provenance guard:** Do not weaken `enforceEvidenceBasisProvenance` (prevents merge-laundering of unverified external claims into `verified_source`); addressed instead via Stage 4 merge-hygiene keeping proven in-spec defects separate from `target_text_only` concerns.
  2. **No file-path parsing from freeform `task` prose:** Parsing arbitrary paths out of `task` is a trust-boundary / secret-smuggling risk; pass plan/spec paths explicitly via `rules`.
  3. **No `test | design | prose` Stage 4 schema enum:** Unneeded schema/repair weight; `Verification Hint` is promoted directly under `Location` instead.
- **Declined v4 rulings (intentional design boundaries):**
  1. **No repo test / mutation execution inside Skeptics:** Executing repo tests violates the tool's read-only, no-code-execution security boundary.
  2. **No reading diff files outside `--root`:** Violates `--root` containment; linked worktrees are supported natively in CAR (M10).
  3. **No language-specific import-graph staging parser:** Deterministic 6-tier diff/source/doc prioritization (M12) solves staging starvation cleanly without per-language parsers.
- **v5 rulings (intentional design boundaries):**
  1. **Keep in-repo `skeptics-reviews/` as default:** Auto-saved reports stay in-repo by default (owner ruling), with optional `report_dir` override (confined to `--root`, or `repo` when `--root` is unset).
  2. **No chunked BAR splitting or BAR `read-only` mode:** Splitting plans by heading blinds cross-task review; `512 KiB` default inline budget + fail-fast exact byte breakdown covers large plans cleanly while preserving BAR isolation.
  3. **Keep `wait_seconds` capped at `120` & no MCP server-initiated completion notifications:** Claude Code auto-backgrounds > ~90s calls; `skeptics_start_review` explicitly tells callers to block on `skeptics_get_review`.
  4. **No one-hop AST call-graph staging (per M13 §5):** `focus_paths` + Plan/Spec CAR target-cited seeding covers high-priority context without per-language parsers.

## Entries

### 2026-12-09 · CritBench · BAR · plan (1c data slice: port of a collaborator's 7 generators and tables)
- Call: skeptics_start_review, mode bar (old version; worktree CAR still refused then), target = the plan, rules =
  the 1c spec, the audit findings, CLAUDE.md; 7 charters, scope tier standard; 7m 54s.
- Findings: 18 total (7 findings, 9 concerns, 2 observations) / 9 applied / 5 made moot by an owner decision /
  3 refuted / 1 folded into an audit.
- Pushback: A-012 (unsorted globs differ on Linux): every glob in her generators is already `sorted(...)`. A-014
  (`src` undefined in a snippet): bound at `gen_class_features.py:47`. A-015 (`python3` missing on Windows):
  present, 3.14.3. All three were target_text_only and one grep each.
- Good: A-009 was real and nobody else saw it: `ci.yml` has `paths-ignore: ['docs/**']`, so the new
  regeneration check would never run on the docs-only PRs that make tables stale. A-002 (a substring check
  passes when a row is appended) and A-003 (exit-code-only check, no input-side control) were sharp
  test-integrity catches.
- Friction / harm: A-005 framed a doc-contents convention as "owner-ruling compliance" and recommended moving it
  to the owner. I relayed it as an owner question; the owner could not see why it mattered ("is this just a
  bad/too strict reading of some random ruling?"). The real question underneath (is this TS table a second copy
  of logic the server will own?) sat in A-010, separately, as a concern. The review split one design question
  into a compliance finding and an architecture concern, and the compliance framing was the less useful one.
- Suggested change: when a finding recommends escalating to the owner, require it to state the user-visible
  effect of each answer; if there is none, downgrade it to a decision the author records. Merge findings that
  differ only in framing (ruling text vs single source of truth) when they name the same artifact.

### 2026-12-09 · DOGMud · Plan CAR on a plan · touch 3b-0a (item buttons, one stacking rule, storage)
- Call: mode auto (became car), plan target, rules = spec + CLAUDE.md + 6 source files passed explicitly
  (stacking.go, inventory.go, storage.go, touch_interact_trade.go, provider.go, gmcp.Char.go); 6 charters,
  standard tier, timeout 15m; 11m 08s. Passing the cited source as rules worked: most findings were
  `verified_source`. Staging still hit the 500-file cap on `world/default/items`.
- Findings: 11 findings, 4 concerns, 4 observations; applied 18 in some form.
- Good: A-001 (Put in would list a quest copy, and storage fades it on the way in, so the button can only
  destroy it) was a real data-loss catch from reading storage.go against stacking.go. A-004/A-014 (one button
  per stack with no Stay and a key that moves with the representative copy: second tap goes stale) were
  right and not something I had thought about. A-006 (the slot number is resolved when the queued line runs,
  so two quick presses take the wrong slot) beat my "slot + SameStack Holds" decision; I moved to an `@uuid`
  form. A-011 (spec 6a line 3, the panel menu, had no step) right.
- Pushback: A-012 (`!id:uuid` refs may not be exact) was wrong once read: FindMatchIn matches the UUID across
  the whole list, and the let-go swap only accepts an ordinary copy whose UUID matches, which none can. Kept
  the press test it asked for since it is cheap. A-007 partly overlapped a fix I had made mid-run (the run read
  the draft before it).
- Missed: nobody saw that putting "(quest gear)" into the payload name would break the panel's icon lookup,
  which resolves by name; found while revising.
- Friction: it read an earlier draft for A-007 after I had edited the file mid-run; a "target changed during
  review" warning would help.
- Suggested change: snapshot the targets at start and say so in the report header (hash), so mid-run edits
  are visible.
