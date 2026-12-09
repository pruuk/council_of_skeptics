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

- **v3 archived entries (`docs/field-feedback-archive.md`):** Six Dec 8–9 entries were resolved in v3 (M10 `7ae3db1` & M11) and archived.
- **Declined v3 rulings (intentional design boundaries):**
  1. **BAR conservative `any` provenance guard:** Do not weaken `enforceEvidenceBasisProvenance` (prevents merge-laundering of unverified external claims into `verified_source`); addressed instead via Stage 4 merge-hygiene keeping proven in-spec defects separate from `target_text_only` concerns.
  2. **No file-path parsing from freeform `task` prose:** Parsing arbitrary paths out of `task` is a trust-boundary / secret-smuggling risk; pass plan/spec paths explicitly via `rules`.
  3. **No `test | design | prose` Stage 4 schema enum:** Unneeded schema/repair weight; `Verification Hint` is promoted directly under `Location` instead.

## Entries

### 2026-12-09 · CritBench · CAR · diff (#672 slice 3: guard fix, census re-pin, 3-D; 791baf0f..26656c2a)
- Build: 0.1.0-dev (commit not readable, as in the other 2026-12-09 entries)
- Call: `skeptics_start_review` + `skeptics_get_review`, mode car, provider claude, `max_reviewers` 8 (7 ran),
  rules = CLAUDE.md AND the plan this time (the lesson from the 3-C run), from a plain clone. Scope tier standard.
  11m 34s.
- Findings: 11 total (10 findings, 1 concern) / 11 sent for fixing, each to be verified first by its own hint
  (mutation or grep) / 0 pushed back so far / 0 noise. Verification results pending; this entry gets a follow-up line.
- **Follow-up (verified):** 10 of 11 true and fixed, with a red bite each. A-002 and A-003 were confirmed by
  mutation (checkpoint comparison skipped; Class and Spell arms returning `Ok(None)`: all 54 tests stayed green).
  **A-010 was false:** its suggested mutant `if !same` is equivalent. `same` means the report holds an Undetermined
  verdict for the pick, and `refuses_apart_from_open_points` refuses on any Undetermined pick (judge.rs:220-227), so
  `same` implies the other conjunct; and its claim that bite (a) is unpinned is contradicted by a logged red run of
  that very test under bite (a). A-007 was partly true: the cost bound is 1 + checkpoints (up to 5), not 3, but the
  suggested reuse of `grow`'s last report does not exist to reuse. A-004's suggested fix (`casting_source`) produced
  20 false findings on Magic Initiate swap keys in the sweep; the right fix reused `walk::feat_pick_casting`.
  Suggested change: a mutation-verify stage would have caught A-010's equivalent mutant before it reached the report.
- Good: passing the plan as a rules file worked. The reviewers quoted its test mandate ("a directed test per new
  check with a planted disagreement") and its cost bound, and raised nothing the plan had already decided (contrast
  A-001/A-002/A-007 in the 3-C entry). A-005 caught that the implementer departed from the controller's stated rule
  (ranking fits dated by re-judging and string-matching gap text instead of a stored date), and A-011 argued
  convincingly that the controller's own card-wide rule was the wrong scope; the controller reversed it. Stage 3
  sensibly rejected one reviewer's AC-60 fix as a regression.
- Missed: no reviewer examined the census re-pin (c10ff99a), although the task text asked; the adjudicator said so
  honestly in the coverage audit.
- Tool friction: the staging cap again (stopped at `spells/level_5.rs`); this time no absence claim rested on the
  missing files. Ten of eleven items are test-strength claims that each need one mutation run to confirm; the report
  gives a good mutation per item, but the tool ran none.
- Suggested change: (1) an optional "verify by mutation" stage for test-integrity findings in CAR, when the repo
  has a runnable test command; even running the suggested mutation for the top items would turn "medium confidence"
  into evidence. (2) When the task text asks a specific question (here, the re-pin's accounting), the coverage audit
  should list it as unanswered up front, not only as a blind spot at the end.

### 2026-12-09 · ED DM Helper · CAR · diff (A8 part 1, `main..a8-part1`, 22 commits, about 60 files)
- Build: 0.1.0-dev (commit not readable: `go version -m` prints no vcs line for the installed binary)
- Call: `skeptics_start_review` + `skeptics_get_review` (wait_seconds 100, never backgrounded), mode car,
  provider claude, 8 pinned charters (intent, ruleset, hostile generalist, test integrity, state
  integrity, concurrency, rules interactions, product UX), rules = the spec, the plan and rulings.md,
  task text listing the plan departures already settled with the owner. Scope tier large, panel cap 6.
  8m 33s.
- Findings: 8 total (5 findings, 1 concern, 2 observations) / 7 acted on / 0 pushed back / 0 noise /
  1 filed as an issue (A-005, a rare lost follow-up command, #269).
- Pushback: none outright. Two of its recommendations were already weighed and rejected inside the
  report itself (A-005's "run pickUp earlier" and "single commit"), which saved me the work.
- Good: A-001 was a real double-rest the per-task blind and contextual reviews all missed: the start's
  follow-up command stamps itself with the live clock, so the stale check it shares can never fail on
  that path. Found by three charters and merged correctly. A-004 (a leftover 2.5 in a box the chosen
  option ignores, refusing the whole start as malformed) was a sharp cross-file catch: the decode
  order in one file against the form's kept input in another. A-003 caught spec drift against an
  approved plan decision whose own "if wrong" column said the spec should change.
- Missed: nothing found afterwards in the Go and JS. It did not run the e2e test (it said so); a
  separate review of the Playwright spec found two flake risks and four assertions that could not
  fail, so e2e specs remain a blind spot for a diff review. The independent whole-branch BAR found
  A-002 too, and found the PD5 "nobody is told" point, which Skeptics only raised as a test gap (A-006)
  and inside A-005's text.
- Tool friction: "stopped staging surrounding repo files: reached max_staged_files cap (500)" on a
  repo whose diff touches about 60 files; the cap filled on unrelated docs (`docs/specs/completed/`).
  The report labels plan lines as `rules/02-...md:115`, a staged alias, so I had to map it back.
- Suggested change: stage files the diff touches and their direct imports before any repo-wide docs,
  so the cap is spent on what the reviewers read. Print rule-file paths as given, not as staged aliases.

### 2026-12-09 · DOGMud · BAR · plan (quest early actions plan 1, with its spec)
- Build: 0.1.0-dev (commit not read)
- Call: `skeptics_start_review` + `skeptics_get_review`, mode bar after two CAR attempts were refused (below), provider
  claude, 6 charters (intent, ruleset, anti-sprawl, hostile generalist, test integrity, state integrity). 11m 37s.
- Findings: 20 total (10 findings, 8 concerns, 2 observations) / 15 acted on / 3 pushed back in whole or part /
  2 were noise.
- Pushback:
  - A-017 ("rememberEarly reads e.quests, which the plan never shows") was wrong. `Engine.quests` is
    `internal/questengine/engine.go:33`. One grep settles it. A BAR on a plan cannot see the repo, but the plan's
    facts table cited `engine.go`, so the reviewer could have flagged "unverified" without making it a concern.
  - A-016 (the drain loop might not end) was wrong. `fire` returns when `guard.MarkVisited` fails, so the loop is
    bounded. This was flagged low, which is fair, but it took a read to dismiss.
  - A-003's second half was wrong. It said the spec's Garve line ("will count once he gives you the job") promises
    something the code does not deliver. Quest 33's "too soon" kills already need `33-start` (`33-*.yaml:102`), so
    the quest is held there and the promise holds. The doc bullet the finding asked for was still worth adding.
  - A-006 recommended "one counts_early trigger per granted token". I took it. It was the best finding of the run:
    it caught a real wrong-line bug on shipped content (quest 28's `look guide` would replay `look dewey`'s lines).
- Missed: nothing found since. The review's strongest results were spec-to-plan drift (narrowed smoke tests,
  a missing same-chain forget test) and tests that pass without the feature (the A-002 sweep hiding `forgetEarly`).
- Tool friction:
  - CAR refused the repo given as a git worktree: "gitdir escapes repo root". The owner says a fix is landing later
    today.
  - CAR refused the main checkout because `.git/config` sets `core.hookspath` ("forbidden"). Many repos set this
    for shared hooks. Fell back to BAR, which then could not verify any engine fact, so several concerns (A-011,
    A-015, A-016, A-017) were "may be" items a repo read would have closed.
  - Stage 3 for hostile-generalist failed semantic validation ("related_finding_ids must not self-reference
    F-007"), so its peer challenges were dropped. That rule should repair by removing the self-reference, not by
    rejecting the whole stage output.
- Suggested change: allow `core.hookspath` (read-only review never runs hooks), or strip it from the review
  checkout's config. Auto-repair self-references in stage 3. In BAR, when the target cites a file:line in a
  facts table, mark claims against it "unverified, cited" instead of raising them as concerns.

### 2026-12-09 · DOGMud · BAR (CAR refused) · code diff (quest early actions plan 1, 2,303-line diff)
- Call: CAR first (`repo` = the worktree, diff origin/master...HEAD): refused at once, "trust boundary
  violation: .git gitdir ... escapes repo root" (the known worktree issue). Fell back to BAR on the
  branch diff written to a file. First attempt with the diff in the session scratchpad was refused
  ("outside configured --root allowlist"), so I copied it into the worktree. Then 6 charters, scope
  tier standard, timeout 15m; 8m 02s. An Opus agent with source access ran a final review in parallel.
- Findings: 12 total (3 findings, 7 concerns, 2 observations) / 6 acted on / 1 confirmed harmless and
  fixed anyway (A-004, deleted-quest case only) / 5 not acted on with reasons.
- Pushback: A-004's main scenario (a reset path that skips ClearQuestToken credits a later run): the
  parallel source review traced every QuestProgress writer and each clears or is quest 11 only; only
  the deleted-quest migration leaks, and those tokens can never fire. A-009 (unseen PushDepth callers
  may pop after a refusal): there are exactly two, `engine.go:185` and `explore.go:66`, both return
  without PopDepth. A-010 (refuse a `has` naming a branched step): would block Plan 2's branched kill
  chains to avoid dead save data. A-011: mirroring the two SKILL.md copies is the project convention.
  A-012: accurate and intended; every challenger already rejected its fix, so it cost nothing.
- Good: A-003 was a real catch no one else made, including the source-reading reviewer: quest 28's
  `hint` opt-in can never do anything (its only `has` is the first step, which remembering already
  needs). It became a loader rule. A-006 (the drain loop's stop lives in another file) and A-002 (a
  cycle test accepting two answers when the result is exact) were correct and cheap.
- Missed: the duplicate-text bug a look_at lesson replayed in the same command causes (I named it as
  known, so fair), and the two duplication points the source reviewer found (the counts_early grant
  computed in three places; a third copy of the rename hop loop). Those need source, which BAR lacks.
- Tool friction: (1) CAR still refuses worktrees, and BAR refuses files outside its root allowlist, so
  a diff from the scratchpad needs copying into the repo, where it risks being committed. Accepting a
  diff file anywhere, or a `diff` argument without `repo`, would fix both. (2) Seven of twelve items
  were target_text_only and settled by one grep each. Same pattern as 12-08 and the spec run.
- Suggested change: let BAR take `diff` text directly (or a path outside the root, read-only), and
  print the grep that settles each target_text_only item as a checklist at the top.
