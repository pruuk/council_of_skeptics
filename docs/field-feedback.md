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

- **v3/v4/v5/v7 archived entries (`docs/field-feedback-archive.md`):** Thirty-five Dec 8–15 entries were resolved across v3 (M10 `7ae3db1`, M11 `9078890`), v4 (M12 `401adfa`), v5 (M13 `5874810`, M14 `af4d06c`), v6 (M15 `7d39d6a`, M16 `54f7759`), and v7 (M17 `42b75b7`, M18 `#25`) and archived.
- **Declined v3 rulings (intentional design boundaries):**
  1. **BAR conservative `any` provenance guard:** Do not weaken `enforceEvidenceBasisProvenance` (prevents merge-laundering of unverified external claims into `verified_source`); addressed instead via Stage 4 merge-hygiene keeping proven in-spec defects separate from `target_text_only` concerns.
  2. **No file-path parsing from freeform `task` prose:** Parsing arbitrary paths out of `task` is a trust-boundary / secret-smuggling risk; pass plan/spec paths explicitly via `rules`.
  3. **No `test | design | prose` Stage 4 schema enum:** Unneeded schema/repair weight; `Verification Hint` is promoted directly under `Location` instead.
- **Declined v4 rulings (intentional design boundaries):**
  1. **No repo test / mutation execution inside Skeptics:** Executing repo tests violates the tool's read-only, no-code-execution security boundary.
  2. **No reading diff files outside `--root`:** Violates `--root` containment; linked worktrees are supported natively in CAR (M10).
  3. **No language-specific import-graph staging parser:** Deterministic diff/source/doc prioritization (M12/M18) solves staging starvation cleanly without per-language parsers.
- **v5 rulings (intentional design boundaries):**
  1. **Keep in-repo `skeptics-reviews/` as default:** Auto-saved reports stay in-repo by default (owner ruling), with optional `report_dir` override (confined to `--root`, or `repo` when `--root` is unset).
  2. **No chunked BAR splitting or BAR `read-only` mode:** Splitting plans by heading blinds cross-task review; `512 KiB` default inline budget + fail-fast exact byte breakdown covers large plans cleanly while preserving BAR isolation.
  3. **Keep `wait_seconds` capped at `120` & no MCP server-initiated completion notifications:** Claude Code auto-backgrounds > ~90s calls; `skeptics_start_review` explicitly tells callers to block on `skeptics_get_review`.
  4. **No one-hop AST call-graph staging (per M13 §5):** `focus_paths` + Plan/Spec CAR target-cited seeding covers high-priority context without per-language parsers.
- **Declined v7 rulings (intentional design boundaries):**
  1. **No allowing `rules` outside `--root`:** Reading arbitrary files outside `--root` bypasses host-directory containment; addressed instead by listing up to 5 allowed `--root` directories in `ErrTrustBoundary` (M18).
  2. **No CAR read access to `git log <diff range>`:** Commit messages are untrusted git history and expand the minimal-git staging surface; pass binding decisions via `rules` or `task`.
  3. **No prior-report diff / "changes since last round" mode:** High state/UX complexity; binding-rulings instructions in `task` already prevent re-arguing settled decisions across rounds.
  4. **No task-prose-driven facts-table reviewer routing:** Parsing freeform `task` prose to assign charter roles is brittle; `Unanswered Task Questions` already surfaces uncovered checks honestly.

## Entries

*(Clean after v7 archival; add new post-v7 entries below, newest first.)*

### 2026-12-21 · Floodv2 · CAR · M15 Team & Capital Modes (provider switch from claude to gemini)
- Build: 0.1.0-dev @ 982d65d
- Call: `skeptics_probe` (mode `car` & `bar`, `provider: "gemini"`) after `claude` subscription intentionally expired
- Findings: N/A (blocked at provider probe)
- Tool friction:
  1. `internal/provider/gemini.go` passed `--allowed-mcp-server-names ""` which Gemini CLI `0.74.1` now rejects with `Invalid policy rule: mcpName is required if specified (cannot be empty). Rule source: Settings (MCP Allowed)`. Patched to non-empty sentinel `"__skeptics_none__"` (parallel to `--extensions none`).
  2. After fixing the flag, standalone `gemini` CLI `0.74.1` with personal Google OAuth (`selectedType: "oauth-personal"`) failed with: `This client is no longer supported for Gemini Code Assist for individuals. To continue using Gemini, please migrate to the Antigravity suite of products: https://antigravity.google` (unless `GOOGLE_CLOUD_PROJECT` / Enterprise or API key is configured).
- Suggested change: Keep the non-empty `--allowed-mcp-server-names __skeptics_none__` fix, and add a first-class Antigravity (`agy` CLI) provider (or document `ollama` / `GOOGLE_CLOUD_PROJECT` fallback) so users who drop Claude and use personal Antigravity/Google subscriptions can run `skeptics` natively.

### 2026-12-21 · CritBench · BAR · #147 five-seat read (spec)
- Build: not recorded (the session did not run `skeptics version`).
- Call: start_review, mode bar, kind spec, one target, a task naming five things to look for; 6 charters; 13m 18s.
- Findings: 10 findings (1 high, 6 medium, 3 low), 9 concerns, 3 observations, 1 dismissed. 21 acted on, 1 declined.
- Good: A-001 (no test showed the five runs are five different seats) was the gap the whole change depends on, and
  the adjudicator kept it high for that reason. A-006 saw that a PR split by language left half of one rule
  unassigned. A-003 sent me back to the data: the table of today against the rule that ships showed shifts three
  times the ones I had told the owner. A-017 caught a false claim ("exactly 1.0" under a floored anchor).
- Good: A-002 quoted two lines of the spec that disagreed (a fact used in one section, listed as unverified in
  another). Reading the source for it changed the public wording.
- Good: the dismissal of F-043 and the trimming of F-012 and F-029's drop-out counts ("subtraction of columns that
  are not comparable") were right. Stage 3 removed noise here.
- Pushback: A-019 (no latency budget for a submission): there is no budget to state, and inventing one in a spec is
  the kind of number the owner has ruled against. Kept as a reported before-and-after pair.
- Missed: nothing found so far. A blind review could not check the facts table, and said so.
- Tool friction: 13 minutes for one 300-line spec, with nine polls at 90 s. The report was 72 KB and over the
  host's limit for a tool result, so it had to be read back from the saved file. It was saved under
  `specs/skeptics-reviews/`, beside the target, and this project keeps them under `plans/skeptics-reviews/`.
- Suggested change: the six charters produced 44 raw items for 22 results, and six of them reported the same PR
  split. A dedup pass before Stage 3 would cut that stage's work. Return the triage table as the tool result and
  leave the full text to the saved file.

### 2026-12-21 · DOGMud · plan CAR · touch 3b-2c Items button (plan, code applied as a dry run)
- Call: start_review, mode auto with repo (ran as car), targets = plan, rules = spec + CLAUDE.md, timeout 15m; 6 charters;
  18m 37s (stage 2 took 9 minutes, stage 4 about 3).
- Findings: 6 findings (2 medium, 4 low), 8 concerns, 5 observations, 1 dismissed. 12 of the 14 acted on, 1 pushed back,
  1 partly.
- Good: A-001 read `distinctLabels` and showed from the plan's own expected arias that the " #1/#2" twins came from one
  item in two places, where the plan blamed two names shortening alike. It went to the owner, who changed the design to
  one button a stack. The challenge round also killed the reviewers' first fix (a label suffix is cut at six characters).
- Good: A-002 traced a last-copy action to the reset and the client's `toTop`, which the plan's hands-on steps
  contradicted. The owner made it a deck-wide rule (back one step) with its own plan.
- Good: A-007 (a use changes the stack key, so the open level resets) came from `items/context.md` alone, and
  `stack_identity.go` confirmed it: `Uses` is not in `stackIgnored`. Thirteen deliberate breaks had not shown it.
- Pushback: A-013 (keep `dim ||` on Throw). Every caller of `moveItem` passes the timer, or `false` where the timer is
  already known ready (`anyMoveLit`) or Dim is unread (`moveProvider.Line`); `touch_attack.go:126, 310`,
  `touch_combat.go:131, 147`. The file was not staged, so the reviewer could not see it.
- Partly: A-008. The quest dead end it feared does not exist: `read` on a carried item fires no quest trigger
  (`read.go` notifies room features only). The labelling point (a plan decision listed beside owner rulings) was right.
- Missed: nothing found so far.
- Tool friction: the 500-file cap dropped 916 files. `touch_attack.go`, `touch_more.go`, `read.go`,
  `stack_identity.go` and `touch_targets_test.go` were not staged, though the plan's diffs and facts table name all five;
  six of the eight concerns were "unverified because not staged". One charter reported it did not check the facts table,
  which was the task's first question.
- Suggested change: fourth run with the same cause. For a plan target, stage every file path that appears in a diff
  header (`--- a/<path>`) or a facts table inside the target before any neighbour. A plan names its own evidence.

### 2026-12-19 · CritBench · CAR · #22 1c slice 5 implementation (`origin/main..b897dcad`)
- Build: 0.1.0-dev (sha not reported)
- Call: start_review, mode car, kind code, rules = spec + plan, 9 focus_paths, one `task` paragraph; 6 charters; 8m 04s.
- Findings: 6 findings (1 medium, 5 low), 2 concerns, 2 observations. Accepted 8, declined 1 (A-007), deferred 1 (A-008).
- Good: A-001 merged five reports of one cause (the submission's state dies with its page) and refused the wrong cure,
  locking the builder while it sends. A-005 and A-006 say to be fixed together, and why: right on both.
- Good: A-002 came out of the challenge round, not a reviewer, and is real.
- Pushback: A-007 doubted that a test could see a planted bug. It can: one run, 14 s, red on "Fighter". The report names
  the exact bite, so checking was cheap, but a tool that could run one test would not have had to ask.
- Missed: nothing found yet. The audit admits that the percentile maths and the re-queue, both in the task, got no look.
- Tool friction: the 16 MiB staging cap again, stopping in a ruleset crate this diff does not touch.
- Suggested change: when the audit names a task question with no answer, run one more reviewer on it before reporting.

### 2026-12-19 · CritBench · Plan CAR · #22 1c slice 5 spec + plan (at `2fc9db1f`)
- Build: 0.1.0-dev (sha not reported)
- Call: start_review, mode auto (ran as car), kind spec, rules = CLAUDE.md, `task` with five questions; 6 charters; 9m 29s.
- Findings: 14 findings (2 high, 5 medium, 7 low), 4 concerns, 1 observation. Accepted 19, declined 0.
- Good: A-002 is the best finding of the arc. Submissions are measured in another party seat than the leaderboard's
  builds. I measured it: 3 to 8 percentile points on average, 34 at most. The spec had promised the opposite.
- Good: A-018 (a player's build named like a party member is scored as that member) was filed as low with low confidence.
  It is real: a build named "Fighter" reads 17.6 damage in place of 32.1. Running it took one minute.
- Good: A-001, A-004 and A-005 are three ways the retry went wrong, each traced through server and page.
- Pushback: A-002 offers "take it to the owner". The project's `docs/rulings.md` had settled it two months earlier, with an
  open issue. The file was not staged and nobody said a ruling might exist.
- Severity: A-018 gives a player wrong numbers and was ranked below a missing line in a context file (A-011).
- Missed: the leaderboard on disk and today's engine carry the same version string but differ in 183 of 580 numbers. The
  version check in the spec rests on that string.
- Tool friction: the 16 MiB staging cap dropped 36 files it had itself ranked first, `leaderboardUtils.ts` and
  `build-eval/src/lib.rs` among them. Four findings had to say "not staged".
- Tool friction: the row-by-row check of the facts table, the first thing the task asked for, was not done; the report
  says so only in the coverage audit.
- Suggested change: for a plan, stage every file the target cites before anything else, in full.

### 2026-12-19 · CritBench · CAR · #22 1c slice 4 implementation (React pages, `bab3ee31..4ceb92ec`)
- Build: 0.1.0-dev (sha not reported)
- Call: start_review, mode car, kind code, rules = spec + plan; 6 charters; 10m 10s.
- Findings: 12 findings (5 medium, 7 low), 3 concerns, 3 observations. Accepted 17, declined 1.
- Good: A-003 (an edit of the rows on screen deletes the ones the page has just called "left out") and A-005 (the site's
  own Build link starts empty, then the first edit wipes the save) both lose a player's work, and my tests had pinned the
  second as correct. A-004 needs two levels and a failed request to see.
- Good: A-007, A-008 and A-012 name tests that were missing or could not fail. All three held when I broke the code.
- Pushback: A-013 wanted Next to wait for refused gear. The spec, given as a rule, says Next passes Behavior and Review
  lists it. It was filed as a low concern, which is the right place.
- Missed: nothing found yet.
- Tool friction: the 16 MiB staging cap again stopped in a Rust crate, before `swap.rs`, which A-014 turned on. The
  frontend diff staged all of `engine-core` first.
- Tool friction: three of the task questions came back unanswered (rules decided in the client, ready against refused,
  picks moving to a wrong place). The report says so, but these were the questions that mattered most.
- Suggested change: give each task question to one named charter, and have the adjudicator send it back when it returns
  without an answer.

### 2026-12-19 · CritBench · Plan CAR · #22 1c slice 4 spec + plan (round 2, at `d9d395c4`)
- Build: 0.1.0-dev (sha not reported)
- Call: start_review, mode auto (ran as car), kind spec, rules = rulings.md, 11 focus_paths, `task` limited to what
  round 1 changed with seven questions; 6 charters; 8m 34s.
- Findings: 11 findings (9 medium, 2 low; none high), 1 concern, 1 observation. Accepted 11, two of them with a simpler
  rule than proposed; the concern was wrong; the observation half accepted.
- Good: A-003 (a refused plan is never sent to `/validate`, so its causes cannot come from there) and A-004 (round 1's own
  fix defined one rule in two places) are both real, and neither shows in the documents alone.
- Good: the adjudicator rejected remedies by testing them against the spec's own rows ("breaks T9's ...").
- Pushback: A-011 wanted a catalog lookup to find which class owns a left-over subclass pick. The fault it fixes only
  holds back too much, the player can clear it, and a plain rule (a level above the checkpoint's number is later) is enough.
- Pushback: A-012 said a ruled warning was missing. `loadoutWarnings` has been in `builder/loadout.ts` since slice 3, with a
  comment naming the ruling's date. The file was in the repo; the search was for the Rust constant's name only.
- Missed: nothing found yet; the code is not written.
- Tool friction: the 16 MiB staging cap stopped inside `crates/build-eval`, though the target is frontend only. Two
  fixtures named in `focus_paths` or the spec were reported as not staged.
- Suggested change: stage `focus_paths` first, then files the target cites, then the rest. For "X is missing", ask the
  reviewer to search for the behavior's words ("switches off", "warn") beside the identifier.

### 2026-12-19 · CritBench · Plan CAR · #22 1c slice 4 spec + plan (round 1, at `6f41a80a`)
- Build: 0.1.0-dev (sha not reported)
- Call: start_review, kind spec, rules = rulings.md; 6 charters; 10m 14s.
- Findings: 16 findings (3 high), 5 concerns, 2 observations, 1 dismissed by the review. All accepted, two solved by
  dropping the edit they were about.
- Good: A-002 (a new build has no class, so the server has no answer and page 1 asks nothing) would have stopped the whole
  builder at its first page. A-003 (counting options against matching them to places) was measured after: the count is
  wrong for 2 of 26 spell groups in the committed answers.
- Pushback: none on the facts.
- Missed: that a refused plan is never sent to `/validate`; round 2 found it.
- Tool friction: the staging cap left out two fixtures the spec cites and the Rust sources, so part of the facts table
  went unchecked.
- Suggested change: list in the metadata which cited files were not staged, so the author knows which facts were not read.

### 2026-12-19 · CritBench · CAR · #22 1c slice 3 implementation (12 TypeScript modules at `dd001964`)
- Build: 0.1.0-dev (sha not reported)
- Call: start_review, mode car, kind code, rules = plan + spec; 8 charters; 12m 36s.
- Findings: 14 findings (6 medium, 8 low), 3 concerns, 1 observation. Accepted 16, narrowed 1, declined 1.
- Good: A-001 (a Drow lineage stays in a Gnome's plan, because every species' lineage has one key) is a real hole in a
  rule two plan reviews had passed, and A-007 names the fake server in my tests that hid it. A-004 caught a verdict
  made up by the client. A-005 found the second half of the stall: an abort in the body would have read as "not JSON".
- Good: several recommendations were narrowed by the challengers before I saw them (keep the carried ability, do not use
  `off_hand: null`), and each narrowing was right when checked.
- Pushback: A-017 wanted Power Word Fortify in the caster's own temporary-hit-point gate. Its points go to up to six
  allies (`cleric.rs:831`), so that gate withholds them. Filed as a low-confidence concern, which is the right place.
- Pushback: A-003 asked for a new storage version. The version it would replace is this branch's own and never shipped.
- Missed: with A-001 fixed, a wrong lineage beside a filled point would read "clear that one", which brings nothing
  back. A-006 and A-001 meet there and neither says so. Found while writing the fix.
- Tool friction: two of the task questions (can a stale answer show as current, can the session loop) went unanswered
  by the reviewers; the report says so, and the adjudicator answered one.
- Tool friction: the 16 MiB staging cap stopped inside `build/features`, so A-017 could not see the spell it is about.
- Suggested change: when the diff adds a hand-written fake of a server, ask test-integrity to list what the real one
  refuses and the fake accepts. That one question finds A-001 and A-007 together.

### 2026-12-19 · CritBench · Plan CAR · #22 1c slice 3 plan + spec, rev 2 (round 2)
- Call: as round 1, 7 focus_paths, `task` limited to the new parts with five questions; 6 charters; 7m 43s.
- Findings: 9 findings (2 high), 1 concern. All accepted, one fixed another way.
- Good: A-002 and A-007 broke the rule I had added for round 1's A-027, with exact edit sequences. A-001 found a submit
  button that could stay off for ever. Binding rulings in `task` were respected: nothing settled was argued again.
- Pushback: for A-007 the review proposed deciding from the pick's key and the levels sent. That is the server's
  placement rule copied into TypeScript, which the owner's decision forbids; its own rationale rejects "send every
  pick" for the extra requests. Letting the server's refusal hold a pick out needs neither and costs one request, only
  when an edit strands something.
- Missed: question 2 (is an absent key the right test for "new") went unanswered by every reviewer in both rounds,
  though `RootKey`'s definition answers it in one read. Questions 3 and 5 were answered in part.
- Tool friction: a 90 s poll after completion returns the whole report again (about 35 KB twice).
- Suggested change: assign each numbered task question to one reviewer, who must answer it or say why not.

### 2026-12-19 · CritBench · Plan CAR · #22 1c slice 3 plan + spec, rev 1
- Build: 0.1.0-dev (sha not reported)
- Call: kind spec with repo, 2 targets, rules = CLAUDE.md + the slice 2 spec, 11 focus_paths, timeout 15m; 6 charters;
  10m 44s.
- Findings: 24 findings (4 high), 4 concerns, 2 observations. Accepted 28, narrowed 2.
- Good: A-003 (the server's doc says legality is not in `refusals`, and my view never read the verdicts that carry it),
  A-004 (carry-forward undoes a cleared off-hand) and A-013 (a swap rule no served field states) are design bugs found
  before any code. A-022 refuted a safety net I had named. Eight weak tests each came with the wrong implementation
  that passes them.
- Pushback: A-001 asked to serve a policy list per spell and feared wrong tactics for a Bonus Action spell in `rules`.
  `engine-core/src/policy.rs:529` says the three on-turn lists are read as one sequence and the cost comes from the
  ability. Only Reactions needed an answer. The report did say it had not checked run time, which made this quick.
- Pushback: A-019 asked to reword the Submit page. Its own comments say it shows ids on purpose.
- Missed: the obvious fix for A-027 (cut the level list) makes the server refuse the later picks, since `prefix` keeps
  a pick it cannot place. The report cites that line for A-002 and does not connect the two.
- Tool friction: question 3 went unanswered, and the report says so. Good.
- Suggested change: when two findings cite the same function, check each recommendation against the other's evidence.

### 2026-12-16 · CritBench · CAR (Plan CAR) · plan `2026-12-16-1c-slice-2-warn-at-choice.md` rev 3
- Build: 0.1.0-dev (sha not reported)
- Call: as rev 2 (Plan CAR, `timeout: 10m`, 8 `focus_paths`, `task` naming the rev 3 changes and unchecked rows);
  8m 10s; all 6 charters reported.
- Findings: 12 findings + 4 concerns + 1 observation / 17 acted on / 1 narrowed / 0 noise. Best: A-001 (the guard's
  probe contract carried no location, so the after-the-fact `refusals` list itself could satisfy it: the exact
  mechanism the guard replaces) and A-002 (unranked ties are met by real users on a bare Artificer/Fighter, verified
  in `one_answer.rs`'s `BASE_PLAN_TIES`). A-009 caught my D-4 fix from round 2 breaking a documented invariant
  (`judge` is menu-free) and risking refusal of legal cards: a review of the previous round's fixes, which is what
  round 3 should do.
- Pushback: A-008 asked for every refusal code to be enumerated in the plan; I took the intent (no mid-task stall)
  but made it a controller checkpoint in Task G, because the exhaustive match generates the list and a hand list
  in a plan is transcription that drifts. A-002 narrowed: the spec (owner-approved) already defers rankings to #701,
  so the ties stay a deferred gap, stated honestly and raised to the owner.
- Missed: nothing I found beyond the report; it again listed its own blind spots (`lower.rs` unstaged).
- Tool friction: the 16 MiB staging cap again stopped before focus file `cand/lower.rs` was reached (now at
  `spells/level_5.rs`): the rev 2 suggestion stands.
- Suggested change: none new.

### 2026-12-16 · CritBench · CAR (Plan CAR) · plan `2026-12-16-1c-slice-2-warn-at-choice.md` rev 2
- Build: 0.1.0-dev (sha not reported)
- Call: `mode auto` (Plan CAR), plan in `targets`, spec in `rules`, 9 `focus_paths`, `timeout: 10m`, `task` naming
  round 1's uncovered priorities; scope tier `standard`; 8m 26s wall; all 6 charters reported.
- Findings: 11 findings + 3 concerns / 14 acted on / 0 pushed back / 0 noise. Strongest: A-002 (my plan's "fail loudly"
  would have turned a malformed client card into a 500, proven by the call order in `main.rs`, five charters
  converging), A-004 (a per-class prepared count cannot answer a bipartite matching), A-003 (three refusal channels
  outside the three enums I matched). The Stage 3 correction on A-013 (rejecting a wrong reuse of D-7 for the
  off-hand) was itself correct and saved me a bad fix.
- Pushback: none.
- Missed: the report itself listed its gaps honestly (facts rows beyond three, D-7 vs decision 2, H-3, spec_refusals
  code by code). Raising the timeout fixed round 1's three timeouts.
- Tool friction: staging stopped at the 16 MiB cap before `cand/lower.rs`, a focus path, so `lowered_policy`'s body
  was never staged; focus paths should be staged before the general repo fill. One title truncated.
- Suggested change: stage every focus path before any non-focus file, and warn by name when a focus path is dropped.

### 2026-12-16 · CritBench · CAR (Plan CAR) · plan `2026-12-16-1c-slice-2-warn-at-choice.md` rev 1
- Build: 0.1.0-dev (sha not reported)
- Call: `mode auto` (Plan CAR picked), plan in `targets`, spec + parent spec in `rules`, 10 `focus_paths`, `task` with
  five numbered priorities "each to at least one charter"; default timeout; 13m 31s wall.
- Findings: 9 (all actionable) / 9 acted on / 0 pushed back / 0 noise. Excellent yield from half a panel: A-002
  (the plan's hand-made string census when a typed `CauseKind` classifier with 66 members already exists) and A-007
  (the guard's map rows were labels its own bites could not make red) reshaped the slice's central guard; A-003/A-004
  found two missing inputs in rules the plan claimed to answer.
- Pushback: none.
- Missed: three charters (ruleset-compliance, intent-requirements, hostile-generalist) timed out at 6m against a 3m
  configured timeout, so the hostile sweep for unlisted refusals and the facts-table pass never ran; the report said
  so plainly. I also found one thing no charter raised: the plan's opener lowering relies on `FirstRoundOfCombat`,
  whose doc speaks of pre-casts; I had to check the engine to confirm the predicate itself costs no action.
- Tool friction: the scope tier came out `small` for a plan whose review needed a 66-member enum and five crates, so
  the default 3m timeout was too short; 4 Stage 4 titles truncated (the triage table shows "…"). One focus path
  (`engine-core/src/policy.rs`, missing its `crates/` prefix: my error) matched nothing, and the warning said so.
- Suggested change: size the timeout tier from the focus paths and the rules' referenced files, not the target's size;
  and when 3 of 6 charters time out, offer an automatic re-run of just those charters with a longer timeout.

### 2026-12-16 · CritBench · CAR (code) · #672 slice 6 implementation, `9cc40c44..10034787`
- Build: 0.1.0-dev (sha not reported)
- Call: `mode car`, `diff`, plan + spec in `rules`, 7 `focus_paths`, `task` with five numbered priorities and the
  known-accepted items (a red test tracked in an issue; test-only machinery by design); 5m 53s wall.
- Findings: 9 (4 actionable, 1 concern, 4 observations) / 6 acted on as code (A-001 to A-005) + 1 as wording (A-006)
  + 1 as a doc LIMIT note (A-007) / 0 pushed back / 0 noise. A-001 was real and worth the run: a positional JSON
  array `[22, plan, cards]` passed `/submit`'s version gate because serde's derived visitor accepts a sequence; three
  Plan CAR rounds and the implementer's tests (`[]`, `42`) missed it. A-005 (repeated keys, last copy wins on the
  value-first route) was the second-best catch and led to a cleaner design (RawValue, typed parse from text).
- Pushback: none. A-008 and A-009 noted only: future-code guard breadth with no reachable defect.
- Missed: priorities 4 (the two TS clients' result mapping) and 5 (the page's stamp-when-absent) got no reported
  scrutiny; the report said so in "Unanswered Task Questions" and the blind-spot list, and I read both myself.
  test-integrity reported `partial` for the same reason. Five priorities in one `task` may be more than a
  6-reviewer panel covers; the Rust-heavy priorities absorbed everyone.
- Tool friction: the staging cap warning again (stopped at engine-core, unrelated to the diff); the report also
  lands untracked in `<repo>/skeptics-reviews/`, which I copy beside the plan and then delete.
- Suggested change: when `task` lists numbered priorities, assign each to at least one charter explicitly (or warn at
  start that N priorities exceed the panel), so a frontend priority is not left to whichever charter has time.

### 2026-12-16 · CritBench · CAR (Plan CAR) · plan `2026-12-16-672-slice-6-errors.md` rev 4
- Build: 0.1.0-dev (sha not reported)
- Call: same shape; `task` listed round 3's four unexamined areas FIRST, "each by every charter"; 7m 43s wall.
- Findings: 12 (8 actionable, 3 concerns, 1 observation) / 12 acted on (A-010 as a checklist line, not the image-build
  change it recommended) / 0 pushed back / 0 noise. Ordering the task list worked: every charter reported `covered`
  and the consumer-side findings (A-001, the page hiding the new fields; A-002, a guard on a type nothing reads)
  were the round's best.
- Pushback: partial on A-010: the recommendation (regenerate the prefill in the image build) is right for a launched
  product; CritBench is unlaunched and the owner's standing call is that temp-page edges are decided cheaply.
- Missed: nothing found yet; execution will tell.
- Tool friction: staging cap warning again; three Stage 4 titles truncated at 120 runes (the triage table's titles
  end in an ellipsis, which hides the claim).
- Suggested change: keep the full title in the finding body when the triage title is truncated (it was), and consider
  a shorter title target in the Stage 4 prompt instead of truncation.

### 2026-12-16 · CritBench · CAR (Plan CAR) · plan `2026-12-16-672-slice-6-errors.md` rev 3
- Build: 0.1.0-dev (sha not reported)
- Call: same shape (6 auto charters, spec in `rules`, 11 `focus_paths`, binding dispositions and a "report only
  defects that fail a task, ship wrong, or leave a test unable to tell" note in `task`); 8m 37s wall.
- Findings: 10 (5 actionable, 4 concerns, 1 observation) / 10 acted on / 0 pushed back / 0 noise. A-003 was the
  round's value: it walked the WHOLE response-role pipeline (struct lookup, `API_OWNED_INTERFACES`, the wire_ts census,
  the ledger's non-empty-array rule) where my H-10 asked only one narrow question; three of its findings would have
  blocked the bump commit's gate. The Stage 3 simplification argument (newtype payload structs instead of a new enum
  parser) was the right design and I adopted it as written.
- Pushback: none.
- Missed: the round explicitly did not examine four task-named areas (D-5, the unparseable body's version, 6-C,
  non-object bodies); "Unanswered Task Questions" and the charter table said so honestly, which is what let me
  target round 4 at them.
- Tool friction: two charters marked `partial`; the gaps were exactly the task's later items, which suggests
  reviewers spend their budget on the first-named topics. Staging cap warning again.
- Suggested change: when the `task` lists N focus items, rotate or assign them across charters (or warn at Stage 1
  that later items are likely to go unexamined), so a list's tail is not systematically skipped.

### 2026-12-16 · CritBench · CAR (Plan CAR) · plan `2026-12-16-672-slice-6-errors.md` rev 2
- Build: 0.1.0-dev (sha not reported)
- Call: same shape as rev 1 (6 auto charters, spec in `rules`, 11 `focus_paths`, binding-dispositions note in
  `task`); 9m 56s wall.
- Findings: 16 (8 actionable, 7 concerns, 1 observation) / 16 acted on / 0 pushed back / 0 noise. It respected the
  binding round-1 dispositions: nothing re-argued. Best catch: A-001, an existing guard (`no_handler_answers_an_error_with_its_text`)
  the plan never named, which the new design would have tripped or been bent around. A-002/A-003 together pushed the
  plan from "a list plus a scan" to one typed enum, a real design improvement. Dismissed F-022 correctly (a count
  that includes the fn definition).
- Pushback: none.
- Missed: nothing found yet.
- Tool friction: same 16 MiB staging cap warning on engine-core despite 11 `focus_paths`. Seven Tier 2 concerns were
  all genuinely useful; the tiering read as conservative rather than noisy.
- Suggested change: none beyond rev 1's staging note.

### 2026-12-16 · CritBench · CAR (Plan CAR) · plan `2026-12-16-672-slice-6-errors.md` rev 1
- Build: 0.1.0-dev (sha not reported by the tool)
- Call: `skeptics_start_review` + `skeptics_get_review`, mode auto (resolved car), provider claude, 6 auto-selected
  charters, `rules` = the spec, `focus_paths` = 9 files; 7m 27s wall. Report saved in-repo as expected.
- Findings: 11 (9 actionable, 1 concern, 1 observation) / 11 acted on / 0 pushed back / 0 noise. A strong round: every
  finding verified in source in under a minute each. Best catches: A-002 (version read after the typed parse; nested
  `deny_unknown_fields` makes a stale client hear `unparseable`), A-003 (a syntax scan cannot see codes passed
  through a helper's parameter, and the planned bite could not go red), A-006 (a census invariant the plan's
  "renamed row" would break), A-008 (my facts row was false; the source says the opposite on purpose).
- Pushback: none.
- Missed: nothing found yet (round 2 pending). The review left axum's `JsonRejection` variants unverified because the
  cargo registry is outside `--root`; I read them myself (`axum-0.8.9/src/extract/rejection.rs:133-138`).
- Tool friction: (1) staging hit the 16 MiB cap before `engine-core/.../price.rs` even with 9 `focus_paths` on a
  docs-only branch; the report says it did not matter, but on an API-only plan the engine crates are irrelevant
  ballast. (2) "Unanswered Task Questions" said only facts rows 47 and 49 were checked; the task asked for every row.
- Suggested change: when a Plan CAR's target and focus_paths name only N crates, stage those crates' trees before the
  rest of the repo (or let the caller pass `exclude_paths`), so the facts-table audit the task asks for has the bytes
  it needs. And let the caller name a small allowlist of dependency sources (a crate version in the cargo registry)
  when a plan's design rests on a third-party type's shape.

### 2026-12-16 · DOGMud · Plan CAR · plan `2026-12-16-follow-unification-f2b-companions.md` rev 1
- Call: mode auto (Plan CAR picked from repo + plan target), rules = spec, timeout 15m; 5 charters, standard tier;
  8m 14s. Staging hit the 500-file cap again (stopped at `internal/configs`), and the cited-path seeding cap too.
- Findings: 11 findings, 3 concerns, 2 observations. Accepted all 16; A-010 kept as a documented decision.
- Good: strong ordering review. A-004 (a hold gate in the one stepFollower loop would stop held companions
  fleeing), A-005 (carry placed after an early return is unreachable), A-007 (pending read after its delete,
  and the adjudicator rejected the "regardless of cause" fix as a regression) and A-003 (my plan would trip
  the repo's own fork guard) were all real, each read from source with line numbers. A-002 found a genuine
  hole: no test pinned "a re-aim never resets the start round".
- Pushback: none outright. A-013 and A-014 were "unverified, unstaged"; I checked both: mob commands are queued
  Inputs that survive a relocation (A-013 real), and instance close drops rooms after MoveToRoom but the carry
  still lands companions (A-014 benign, now a decision row).
- Missed: it said itself that no reviewer walked the facts table, which the task asked for first; that remains
  my job. The NewRound listener order it flagged as unknown was one grep (`hooks.go:53` vs `:83`).
- Suggested change: when the task asks to "check every fact in the facts table", dedicate one reviewer to it
  and stage each cited `file:line` first (the seeding cap cut exactly those).

### 2026-12-16 · DOGMud · CAR · diff `origin/master..HEAD` on `feature/follow-f2b` (5 commits)
- Call: mode car, rules = plan + spec, 13 focus_paths, timeout 15m; 6 charters, large tier; 8m 54s. Staging hit
  the 500-file cap again (stopped at `internal/characters`).
- Findings: 4 findings, 2 concerns. Accepted all 6.
- Good: A-001 was a real ordering bug my plan review missed: a queued `pathto` (and a queued path-step exit)
  survives a carry or rejoin and walks the companion away with no record left. The adjudicator also rejected two
  reviewers' fixes with good reasons (an in-process SetPath would break the repo's fork guard; a generic check in
  advanceMobPath would break scripted and errand routes). That challenge round earned its cost.
- Pushback: none on substance. I chose a different fix than recommended (a self-heal rule in the engine instead of
  a check inside `pathto`), because charmed mobs can still tick behaviour trees, so "a found-only pathto on an
  untracked companion is stale" could drop a legitimate route.
- Missed: it said itself it never checked double steps, lost assertions from deleted tests, or vacuous guards,
  all named in the task. A-006 (a planned test silently not written) was the kind of thing a plan-vs-diff checklist
  pass should catch every time.
- Suggested change: for a CAR whose rules include a plan, generate one mechanical item per named test in the plan
  and grep the diff for it; report missing names as findings before any reviewer runs.

### 2026-12-16 · DOGMud · Plan CAR · plan `2026-12-16-follow-unification-f2c-sweep-and-bonded.md` rev 1
- Call: mode auto (Plan CAR), rules = spec, 9 focus_paths, timeout 15m; 5 charters; 7m 17s. Staging cap hit again.
- Findings: 7 findings, 2 concerns, 2 observations. Accepted all 11 (A-011's simplification adopted: no new flag).
- Good: test-integrity was the star. A-001 (my plan described a fixture's route wrongly, so the key answer-13 test
  and a mutation proof could not work), A-002 (a round-reset test that passes with the feature ignored) and A-003
  (a new module test that cannot fail because the fixture leaves the setting off) were all real and from source.
  A-006 caught a commit-order hazard I had reasoned past. The adjudicator correctly refuted one sub-claim (F-010).
- Pushback: none.
- Missed: I asked for one reviewer to check every facts row first; the report says S5, S9, S12, S13, S14 were never
  checked. Second run in a row the facts-table request was not honoured.
- Suggested change: same as before, a dedicated facts reviewer whenever the task text says "facts table".

### 2026-12-16 · DOGMud · CAR · diff `origin/master..HEAD` on `feature/follow-f2c` (3 commits)
- Call: mode car, rules = plan + spec, 11 focus_paths, timeout 15m; 6 charters, large tier; 3m 54s (fast).
- Findings: 4 findings, 1 concern, all low. Fixed 4; A-005 already settled (the test was run failing-first).
- Good: A-004 was a sharp test-integrity catch (the stale exit could never fire in that fixture); A-001 caught my
  agent's doc calling a sweep a "carry"; A-003 a real guard gap.
- Pushback: A-005 asked for evidence the probe can fail; it existed (the implementer's red run) but the tool had no
  way to see it. A field for "failing-first evidence" in the plan or PR would save this kind of item.
- Missed: asked again to mechanically check every plan-named test exists; again not done ("No reviewer reported a
  mechanical check"). Third run in a row an explicit first instruction in the task text was skipped.
- Tool friction: the auto-saved report lands in the worktree root `skeptics-reviews/`; I deleted that folder
  thinking it was a diff dump and had to restore the report by hand. Saving CAR reports beside the plan named in
  `rules` (or naming them `car-report-*`) would avoid this.

### 2026-12-16 · DOGMud · Plan CAR · `docs/superpowers/plans/2026-12-16-follow-unification-f3a-shadow.md`
- Call: mode auto (Plan CAR), rules = spec, timeout 15m; 5 charters; 7m 59s.
- Findings: 5 findings, 2 concerns, 3 observations, 1 dismissed. Applied all but A-008 (tests stay in hooks; reason
  corrected) and A-010's LeaderOf part (a double read of one map is cheap).
- Good: A-001 caught a real spec requirement (unsensed shadower catch-up, spec 1.5a) that fell between my three
  sub-plans; A-004 caught a red step that could not compile; A-007 noticed my "light every room" change would move a
  statistical test's odds, which I confirmed (the sense roll reads arrival light). The dismissal of F-017 was argued
  from source and correct.
- Pushback: A-006 claimed a narration-guard risk without seeing the guard; grep showed no entry for either line. The
  invariant point was still worth applying.
- Missed: asked to check facts S1-S19 mechanically first; no reviewer reported doing so (fourth run in a row).
- Tool friction: staging capped at 500 files before reaching `internal/actions/shadow.go` and the guards, both cited
  in the plan; cited paths should outrank the generic help-template sweep.

### 2026-12-16 · DOGMud · CAR · diff `origin/master..HEAD` on `feature/follow-f3a` (4 commits)
- Call: mode car, rules = plan + spec, 6 focus_paths, timeout 15m; 6 charters, large tier; 6m 20s.
- Findings: 4 findings, 2 concerns, 3 observations, 1 dismissed, all low. Fixed A-001 to A-004 and A-008.
- Good: A-002 (arrival tests never send a flee, so a flee gate would pass) and A-003 (a count-based message
  assertion that lets a wrong extra line through) are real test-integrity catches with runnable mutations. A-001
  caught doc drift my docs agent left in three places. The F-001 dismissal was argued correctly from source.
- Pushback: A-006 (guard weakened) was already covered by `follow_fork_guard_test.go`, which pins every command in
  `internal/follow` to two functions; the reviewer said so itself but could not see the file (staging cap). A-009
  re-raised a double read the plan's own decisions table had kept after the Plan CAR. A-007 asked for help text
  beyond the owner-approved wording.
- Partly confirmed: A-005 (two end lines) is real in data (condition 87 has `end_actee`), but it is the existing
  behaviour of every EndShadow path; treated as a separate issue, not this diff.
- Tool friction: the 500-file staging cap again dropped a guard and a data file that the focus_paths' own code
  calls; staging the callees and data of focus_paths first would have closed both concerns.

### 2026-12-16 · DOGMud · Plan CAR · `docs/superpowers/plans/2026-12-16-follow-unification-f3b-followers-setting.md`
- Call: mode auto (Plan CAR), rules = spec, 13 focus_paths, timeout 15m; 5 charters; 10m 41s.
- Findings: 9 findings, 3 concerns, 3 observations. Applied all but A-012.
- Good: A-001 was a real high: a `pathto` queued before the switch survives `endTracksOf`, and my gate on
  `startTrack` removed the only recovery; the reviewer tied it to a staged test that shows the stale route. A-002
  (a dedup test made vacuous by `alreadyFollows`) and A-003 (no on-to-off leader-change cell) are sharp
  test-integrity catches. A-005 found a rule (N1, CategorySystem only to the actor) I had not read.
- Pushback: A-012 (test-order leak) was wrong: `seedAllRegistries` builds users fresh per scene, which a grep
  shows; it was outside the staged files. A-010 is a design call, not a defect; I took it as a decision.
- Missed: asked first for a mechanical check of facts B1-B36; the report says only four rows were examined
  (fifth run in a row this request is not honoured).
- Tool friction: the 500-file cap again; focus_paths were 13 files but `seedAllRegistries` and `advanceMobPath`,
  one call away from them, were not staged.

### 2026-12-16 · DOGMud · CAR · F3b build (`origin/master..HEAD`, followers setting)
- Call: mode car, rules = plan + spec, 15 focus_paths, timeout 15m; 6 charters; 7m 05s.
- Findings: 4 findings, 3 concerns, 2 observations; no high. Applied A-001 to A-005, A-007, A-009; A-006 taken to
  the owner as a product question; A-008 left (a deliberate plan decision with a mutation proof, as the report says).
- Good: A-004 is a real player-visible duplicate (a `follow` follower who then joins the off leader's party reads a
  second "stay put" line) that matched the plan's literal row but broke the spec's "only those whose walking
  changed"; nobody on my side saw it. A-002 caught a subagent's deviation from the plan (direct HandleLeave call
  instead of listener dispatch). A-003's three mutations are each concrete and checkable.
- Pushback: none on substance. A-005 says the guard "locks in" a redundant gate; true, but the plan put it there on
  purpose. The wrong "loaded save" comment was the real defect, and the reviewer found it.
- Missed: the help templates were staged but not read against the owner's wording (the report admits it). No
  reviewer ran a test or a mutation; every test-strength claim was reasoned, which held up this time.
- Tool friction: the 500-file cap again (fleeFollowers and hooks listener registration unstaged, which forced A-007
  into target_text_only); a stage-4 title truncated at 120 runes.

### 2026-12-18 · DOGMud · Plan CAR, two rounds · `docs/superpowers/plans/2026-12-18-follow-unification-f3c-sensed-shadower.md`
- Call: mode auto (Plan CAR), rules = spec, timeout 15m. Round 1: 19 focus_paths, 5 charters, 8m 23s. Round 2 (revised
  plan): 17 focus_paths, 3 pinned charters, 4m 21s.
- Findings: round 1: 10 findings (2 high), 2 concerns, 1 observation. Round 2: 3 findings, 1 concern, no high. Applied
  all but round 1's A-013.
- Good: round 1's A-001 and A-002 are the best catch so far. `Actor.AddCondition` only queues, so my shake-off on the
  opening roll could never fire and most of my new tests had no live shadow. I confirmed both in `userrecord.go:532`
  and `Condition_ApplyConditions.go:27`. A-011 found the opposite branch of the same bug. Round 2's blind-spot note
  (an unlit fixture room could let a test pass through the lost-sight path) was as useful as a finding.
- Pushback: A-013 (one helper for the Followers-off exemption) declined: the four sites differ on companions, and a
  behaviour test covers the one that could leak.
- Missed: a fact-by-fact check of C1 to C16 and a compile check were asked for first; the report says neither was done
  (sixth run in a row for the fact check). It does now say so plainly under "Unanswered Task Questions", which helps.
- Tool friction: the 500-file cap again; `internal/users`, `internal/mobs` and `ApplyConditions` were one call away from
  the focus_paths and unstaged in round 1, so the key fact was proven only from comments and context files.

### 2026-12-18 · DOGMud · CAR · F3c build (`origin/master..HEAD`, sensed shadower)
- Call: mode car, rules = plan + spec, 15 focus_paths, timeout 15m; 6 charters; 6m 40s.
- Findings: 10 findings, 1 concern, 1 observation, all low; no production defect. Applied A-001 to A-010. A-011 answered
  with a comment. A-012 declined (the report itself calls it optional, and says the sites ask different questions).
- Good: A-009 is the best of them: the only no-catch-up test could not tell the owner's chosen option from the one they
  rejected. A-005 and A-006 named real untested branches with an exact mutation each. A-001, A-002 and A-010 read the
  help as a player would; the plan's own wording was at fault, and two plan rounds had not caught it. In A-008
  the challenge round caught that the first suggested fix would have been flaky.
- Pushback: A-011's prune on insert is not worth the code: ids come from a counter and are never reused, so a leftover
  entry is a few ints and can't give a wrong answer. It also rested on despawn callers the report had not seen.
- Missed: nothing found so far. Nobody ran a test or a mutation, as the report says.
- Tool friction: the 500-file cap again. For a diff target the report was saved to a new `skeptics-reviews/` folder at
  the repo root; with a plan passed in `rules`, beside that plan would be the better default.

### 2026-12-18 · DOGMud · Plan CAR · `docs/superpowers/plans/2026-12-18-follow-unification-f4-npc-parties-and-packs.md`
- Call: mode auto (Plan CAR), rules = spec, no focus_paths, timeout 15m; 5 charters; 7m 00s.
- Findings: 7 findings (2 medium, 5 low), 1 concern, 1 observation. Applied all nine.
- Good: A-001 found a fourth sender of a bare exit name that my own grep missed (the argument was an indexed slice, not
  a variable named exit). A-002 found a real carried-over bug, a stale route turning a guard round, and the challenge
  round rejected the obvious fix (clear every route) because it would erase patrols. A-006 refuted my guess that one
  guard covered another, with the trace.
- Pushback: none. A-002's suggested patrol exclusion is not needed: patrols use a plain `pathto`, so the found-only test
  already spares them.
- Missed: nothing found so far. The report again says no reviewer did the fact check, the compile check or the
  behaviour-loss comparison, the first three things the task asked for.
- Tool friction: the 500-file cap dropped 1,489 prioritized files, the seeders tests among them (A-008 stayed a concern).

### 2026-12-18 · DOGMud · CAR · F4 build (`origin/master..HEAD`, NPC parties and mob packs)
- Call: mode car, rules = plan + spec, 16 focus_paths, timeout 15m; 6 charters; 6m 28s.
- Findings: 1 finding, 2 concerns, 5 observations, all low; no production defect. Applied all eight.
- Good: A-003 is the kind of thing the task asked for, a behaviour loss the plan did not name (a member no longer
  takes the leader's own exit). A-002 caught a patch note that promised more than the code does. Stage 3 stopped the
  fix that would have reopened a settled spec decision.
- Pushback: none on the findings. A-003's failure case does not occur in our world: a scan of 1,307 room files finds two
  rooms with two exits to the same place, none locked. It became a plan row, no code.
- Missed: the timing question, named in the task, went unanswered (the report says so). security-abuse gave no account
  of what it checked.
- Tool friction: the 500-file cap dropped 1,469 prioritized files; the behaviour trees that decide A-002 were unstaged.
- Suggested change: assign each explicit task question to one charter at the start, so it is not left to chance.

### 2026-12-18 · DOGMud · Plan CAR · `docs/superpowers/plans/2026-12-18-touch-roll-up-menus.md`
- Call: mode auto (Plan CAR), rules = two specs, 9 focus_paths, timeout 15m; 6 charters; 9m 23s.
- Findings: 10 findings (2 high), 4 concerns. Applied all but half of A-002; A-012, A-013 and A-014 became written
  decisions.
- Good: A-001 (a level read under a held mutex) with the exact provider path that deadlocks. A-005 is the best: my key
  scheme would have refused a press an owner ruling says must run, and the fix made the code simpler. A-004 and A-007
  showed two of my tests could not fail, each with the trace. A-008 refuted a "needs no change" line.
- Pushback: A-002 (high) says one tap on Pick lock "can spring the trap". It can't: `picklock.go` opens a mini-game, and
  a trap fires only after a wrong move. All five challengers agreed from a code comment ("a pick can spring a trap")
  and nobody opened `picklock.go`. The owner spotted it at once. The Defuse half is right (one roll, `defuse.go`).
- Missed: starter spells make the plan's "no spells known" row and patch note nearly unreachable; only the hands-on
  step was questioned. Depth, stay refresh, the screen-reader fold and `ids.go` were named in the task and
  went unanswered (the report says so).
- Tool friction: the 500-file cap again. `touch_targets.go` and the golden record decide three findings and were unstaged.
- Suggested change: when a finding rests on what a command does, require a reviewer to open that command's handler; a
  comment elsewhere is a claim, not evidence.

### 2026-12-18 · DOGMud · CAR · #1044 build (`origin/master..HEAD`, touch menus of one option)
- Call: mode car, rules = plan + spec, 15 focus_paths, timeout 15m; 6 charters; 6m 31s.
- Findings: 3 findings (1 medium, 2 low), 1 observation. Applied all four.
- Good: A-001 is a real unasked room change that the plan's own "no extra hold" row had missed: Stand and the new exit
  share one cell. The trace ran from the server's layout table to the client's hold. The challenge round improved the
  fix (hold that cell only; a hold alone does not cover the keyboard). Six reports of A-003 were merged into one.
- Pushback: none.
- Missed: Cancel shares that cell too (`layout.go` CellActing), and a double tap on Cancel is likelier than on Stand.
  The evidence line reads the very table that shows it. The finding names Stand and Wake only.
- Missed: five of the seven questions in the task went unanswered (the report says so). Third run in a row.
- Tool friction: the 500-file cap dropped 292 files. `modules/gmcp/gmcp.Buttons.go`, which decides the touch window,
  was unstaged; I had named `gmcp.ButtonPress.go` in focus_paths, not its neighbour.

### 2026-12-18 · DOGMud · Plan CAR · `docs/superpowers/plans/2026-12-18-touch-command-bar-3b1c2-people.md`
- Call: kind spec with repo (Plan CAR), rules = CLAUDE.md + spec, no focus_paths, timeout 15m; 6 charters; 6m 58s.
- Findings: 11 findings (1 medium, 10 low), 3 observations. Applied all but A-009, which went to the owner as a question.
- Good: A-001 (a button shown in the dark that can only be refused) with one check that covers dark, hidden and gone;
  stage 3 rejected the two narrower fixes. A-006 (an old Accept answering a newer invitation), with the note that the
  leader's id alone is wrong in the press check. A-010 refuted a claim I had written as fact in three places.
- Pushback: none on the findings. A-006 asked for the party's identity in the item key; I used the leader's id there, since
  a counter would make the recorded test file depend on test order. The press check holds the party itself.
- Missed: nothing found so far.
- Tool friction: the 500-file cap dropped 724 files. `attack.go`, `set.go`, `usercommands.go` and `touchdeck.js`, each
  cited in the plan's facts table, were unstaged, so four facts went unchecked.
- Suggested change: stage the files a plan's own facts table cites before the surrounding repo.

### 2026-12-18 · DOGMud · CAR · People menu build (`origin/master..HEAD`, plan 3b-1c-2)
- Call: mode car, rules = plan + spec, 15 focus_paths, timeout 15m; 6 charters; 7m 05s.
- Findings: 5 findings, 1 concern, 4 observations, all low. Applied 7; A-008 and A-010 became written decisions, A-006
  is dormant (PvP ships disabled, and no code calls `SetAutoAttack`).
- Good: A-004 (Leave was not bound to its party while Accept and Decline were) is an inconsistency inside my own file.
  A-003 kept the button at a shape so its absence leaks nothing, and rejected the blanket fix. A-005 found a test that
  could not fail.
- Pushback: A-004 asked for `PartyIdInternal` in the key. It is a counter handed out on first call, so the recorded test
  file would depend on test order; I kept the leader's id, and the press check holds the party itself.
- Missed: the plan review the same day raised the press binding for Accept and Decline and passed over Leave, which has
  the same shape three lines away.
- Missed: `follow stop` told someone only invited that they are in the party (`follow.go`, `parties.Get` without
  `IsMember`). `internal/follow` was in focus_paths and the diff's own comments explain the trap. The page run found it.
- Better: all five task questions were answered, two of them by the adjudicator.
- Tool friction: the 500-file cap dropped 694 files; `harm_authorization.go` and `rooms.go` (`CanPvp`) were unstaged.
- Suggested change: when a diff documents a trap ("X also returns Y"), grep the focus paths for other callers of X.

### 2026-12-18 · DOGMud · Plan CAR · `docs/superpowers/plans/2026-12-18-touch-command-bar-3b1c3-party.md`
- Call: kind spec with repo (Plan CAR), rules = CLAUDE.md + spec, 16 focus_paths, timeout 15m; 6 charters; 5m 41s.
- Findings: 5 findings (1 medium, 4 low), 1 concern, 2 observations. Applied all but the concern.
- Good: A-001 is a real bug in tested code: the question's words followed live state and the prompt knows a question by
  its text, so two changes could disband after a No. It came with the trace and a test to write, and six reports were
  merged into one. The follow-up list named the shipped command with the same fault (`dismiss.go`); now DOGMud #1078.
- Good: A-002 found that my id check was never decisive in a test, with the one-line change that proves it.
- Pushback: A-006 (concern) falls on logout: `internal/hooks/PlayerDespawn_HandleLeave.go` takes the player out of the
  party. The report said it could not see that file, which is the right way to file it.
- Missed: nothing found so far.
- Tool friction: the 500-file cap dropped 263 prioritized files. Two of the four task questions went unanswered by the
  reviewers; the adjudicator answered both.
- Tool friction: a call with `target` instead of `targets` is refused, with the whole schema in the error. That was
  enough to fix it at once.
- Suggested change: naming `internal/buttons` (a folder) in focus_paths may be what filled the cap. Say in the estimate
  how many files each focus path adds.

### 2026-12-18 · CritBench · CAR · #22 1c slice 2 (PR #705, `origin/main..fc01ee9f`)
- Call: mode car, rules = plan + spec, timeout 15m; 6 charters; 8m 58s. `fc01ee9f` is the branch without its recaptured
  fixtures, made only to fit the diff cap.
- Findings: 11 findings (3 medium, 8 low), 5 concerns. Applied all 16.
- Good: A-001 (a comparison build the card's policy does not fit was read as "no ties", so an unrelated pick was blamed)
  and A-002 (a tie restated on a pick kept the card out of the gap log) are real and were invisible to a green suite.
  A-004 and A-012 were real too. A-006 and A-007 named two probes that could not fail.
- Pushback: none on substance. A-009 feared a hidden disagreement behind loose probes; comparing payloads found none.
- Missed: the snapshot says nobody assessed whether `less_ties_the_card_ranks`, the sweep guard this diff relaxed, can
  hide a disagreement. The task asked about it, and it is the riskiest line in the diff.
- Missed: four of the eight task questions went unanswered (the report says so). I answered them from source.
- Tool friction: the first call was refused because the diff passed 4,194,304 bytes, nearly all of it JSON fixtures.
- Tool friction: the 16 MiB staging cap left files unstaged, `content/spells` among them, which A-012 rests on.
- Suggested change: let a call exclude paths from the diff, so recaptured fixtures need no throwaway commit. Send any
  guard or test the diff relaxes to test-integrity as a question it must answer.

### 2026-12-19 · DOGMud · CAR · touch 3b-1c-3 Party menu and the party fight rule (`origin/master..HEAD`)
- Call: start_review, mode car, rules = plan, 4 focus paths, timeout 15m; 6 charters; 4m 19s.
- Findings: 4 findings (1 critical, 1 medium, 2 low), 2 concerns. A-001, A-003 and A-004 applied; A-002 is a real gap
  and went to the owner; A-005 and A-006 follow an owner ruling or cannot change a kill's loot.
- Good: A-001 was a live compile break. An edit of mine had lost a space minutes before, and six reports were merged
  into one. It also guessed right that the two lost spaces had one cause.
- Good: A-002 (a shot into the next room credits damage without putting the shooter in a fight) is a way round the rule
  that neither I nor 24 deliberate breaks had found. It names the existing test that proves it.
- Good: A-003 found a wrong reason in a refusal, and that my test matched only the start of the line.
- Pushback: A-006, quit while only your creature fights: the player and the creature leave the game together, so no kill
  follows for them. Only the plan's fact needed a better wording.
- Tool friction: the 500-file cap dropped 142 prioritized files, and `internal/hooks`, where a kill shares its loot, was
  not staged. The plan named those files as facts F16 and F17.
- Suggested change: stage the files that the plan or spec in `rules` names in its facts table before general staging.

### 2026-12-19 · DOGMud · plan CAR · touch 3b-2a Character menu and bounty screens (plan, code applied as a dry run)
- Call: start_review, mode auto with repo (ran as car), targets = plan, rules = spec, timeout 15m; 6 charters; 6m 12s.
- Findings: 9 findings (1 medium, 8 low), 3 concerns, 3 observations. Acted on 12; two pushed back, one listed as a decision.
- Good: A-001 (staff lose an offline target's id) contradicted the plan's own reason for keeping the staff screens, and
  no test could see it. Four reports merged into one.
- Good: A-004 went past a wrong fact to its cause: the first leaderboard count runs with a board size of zero. I had seen
  the empty board on a live server and written it down as normal. It also warned that the obvious rewording would hide
  the fault.
- Good: A-007 and A-009 found a filter that stopped working and a fixture with open bounties only. Both led to tests.
- Pushback: A-010 (justice should stop storing the id in its reasons): saved bounties keep the old text, so the screen
  needs the conversion either way; with the A-008 fix both current wordings read in words.
- Pushback: A-011 (a save loaded per offline row): true of players' lists, but few bounties are open at once and `mail`
  loads a save the same way. Moving the call off the staff screens, for A-001, removed the larger case.
- Missed: nothing found so far.
- Tool friction: the 500-file cap dropped 506 prioritized files, and `internal/users` was not staged, which A-011 needed.
- Suggested change: as in the last entry, stage the files named in the plan's facts table first. Here they were about 15.

### 2026-12-19 · DOGMud · CAR · touch 3b-2a Character menu and bounty screens (`561ed9dd3..HEAD`)
- Call: start_review, mode car, rules = plan, 14 focus paths, timeout 15m; 6 charters; 4m 57s.
- Findings: 2 findings (low), 2 concerns, 4 observations. Applied 5; one filed as an issue; one to the owner; one pushed
  back.
- Good: A-003 is a real live bug older than the diff: bounties are given an end that nothing enforces, so hunters keep
  coming. It gave the one grep that settles it, and warned against pruning inside a read.
- Good: A-004 asked the right question. Its guess was wrong (a player's kill does pay,
  `internal/hooks/PlayerDeath_BountyResolve.go` killPlayer), but checking it showed that shipped config has
  `PVP: disabled`, so no player can do what the line says.
- Pushback: A-001 again (one save read per offline row): nothing measured, few open bounties, and it was already weighed
  in the plan review. A repeat finding could cite the earlier report.
- Missed: that `PVP: disabled` makes the player-target line impossible; it looked only at the payout.
- Tool friction: `internal/hooks` was not staged, so both concerns could not be settled. The cap dropped 589 files.
- Suggested change: when a concern names files it needs, let the adjudicator stage and read those few before it reports.

### 2026-12-19 · DOGMud · plan CAR · touch 3b-2b item groundwork (plan, code applied as a dry run)
- Call: start_review, mode auto with repo (ran as car), targets = plan, rules = spec, timeout 15m; 6 charters; 6m 49s.
- Findings: 8 findings (1 medium, 7 low), 3 concerns, 1 observation. All 12 were right and all were acted on.
- Good: A-001 (in a fight, a lit button gives away a hidden creature) was the same leak the plan rejected out of a fight.
  23 deliberate breaks had not shown it. The challenge round also saw that the obvious fix breaks the half-dark fight
  with a player, and named the rule that works.
- Good: A-005 led to less code: `get` now uses the finder storage already had, and a new parser was deleted.
- Good: A-002 (a commit whose tests cannot compile yet) changed the task order; each task now builds on its own.
- Pushback: A-010 in part: the panel's menu offers no Salvage, and the result follows an owner ruling. The text and tests
  were worth adding.
- Missed: that a foe in another room must not light the button. My own break found it after the fix.
- Tool friction: the 500-file cap dropped 728 files, and neither `webclient-pure.html` nor `items.Item.Equals` was staged,
  though the plan's facts table names the first. Two questions went unanswered for it.
- Suggested change: third time today: stage the files named in the plan's facts table first.

### 2026-12-19 · DOGMud · CAR · touch 3b-2b item groundwork (`a59fb7d0a..HEAD`)
- Call: start_review, mode car, rules = plan, 16 focus paths, timeout 15m; 6 charters; 4m 56s.
- Findings: 1 finding (low), 2 concerns, 2 observations. Applied 4; one pushed back.
- Good: A-003 was a real test gap: two sources of "who fights you", one deliberate break for both. Two new breaks and one
  test now tell them apart. A-001 found stale lines in the spec the next plan will be written from.
- Good: the audit says plainly which of my questions nobody answered (item loss, wrong item), so I checked those by play.
- Pushback: A-005 (a grey Throw still opens and can spend the item): the approved plan states it, and typing it does the
  same.
- Missed: nothing found so far.
- Tool friction: the task named item loss first, and two charters reported no check of it. The cap dropped 773 files, test
  helpers among them, so both test concerns stayed unsettled.
- Suggested change: give each question in `task` to a named charter, and have it report a result even when it finds nothing.
