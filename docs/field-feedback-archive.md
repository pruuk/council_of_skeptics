# Skeptics MCP: Field Feedback Archive (v3 — M10 & M11)

Archived entries from `docs/field-feedback.md` that were triaged into the v3 roadmap (Epic `#13`: M10 `#14` and M11 `#15`). Entries are preserved verbatim with their v3 resolution appended.

---

### 2026-12-09 · CritBench · CAR · diff (#672 slice 3, commit 3-C, df3097fc..a37bda0f, 53 files)
- Build: 0.1.0-dev (commit not readable, as in the entry below)
- Call: `skeptics_start_review` + `skeptics_get_review`, mode car, provider claude, `max_reviewers` 8 (8 charters:
  ruleset, intent, anti-sprawl, hostile generalist, test integrity, rules interactions, state integrity, product UX),
  CLAUDE.md as rules, task text naming the plan sections. Run from a plain clone (see the entry below). 7m 15s.
- Findings: 7 total (2 findings, 3 concerns, 2 observations) / 3 acted on (A-003, A-004, A-005 in part; plus the
  test half of A-001) / 4 pushed back / 0 noise.
- Pushback: **A-001** (medium, "gap log regression: open points suppress coverage rows"): the code reading is right,
  but the behaviour is the plan's stated intent, plan Task 3.2b line 651: "`refused_only_by_coverage` keeps its
  meaning (a card with open points is not a coverage-only refusal)". The reviewer noted "the plan document was not
  staged" as a blind spot, although the task text named the plan file and line numbers. Kept: its point that no test
  pins the open-point case. **A-002** (raw JSON key in the Submit page's refusal line): plan Task 3.4 says "the
  server's ids, as the page does today; the 1c builder words them", so it is deferred work by design. **A-006**
  (`wizard_book_point` is dead): wrong; it is called at `lower.rs:8894`, a file past the staging byte cap.
  The finding should have been downgraded once staging was truncated. **A-007** (rulings.md still says pending):
  plan Task 3.6 owns that edit, in a later commit of the same slice.
- Good: A-003 is real and cheap (the frontend refusal list reads `undetermined` for picks and card spells only, not
  class entries or held weapons), and Stage 3 rated it correctly as latent rather than medium. A-005's per-capture
  point was useful: the four flipped captures now refuse on open points alone (checked: every reason is a blank
  species, background, subclass or the like), so they no longer witness the case their names describe.
- Missed: nothing found so far that the review missed; the fix-up gate may change this.
- Tool friction: (1) the staging cap (16 MiB) cut the repo at `build/features/bard.rs`, and a negative claim
  ("no callers") was then made over the truncated set and kept at high confidence. (2) The task text pointed at
  plan lines, but the plan was never staged: rules accept files, the task field does not. Passing the plan as a
  `rules` path would have answered A-001, A-002 and A-007 from the source.
- Suggested change: (1) when staging is truncated, any absence claim ("dead", "no callers", "never set") is capped
  at Tier 2 with the truncation named; (2) stage files the task text names by path; (3) say in docs/mcp.md that the
  plan or spec should go in `rules` for a CAR of planned work.
**Resolution:** Fixed (M11: single-source truncation absence-claim rule across Stage 2/3/4 + both evidence paths, Stage 4 Tier 2 placement & Tier 1 precedence exception, and `rules` plan/spec guidance in MCP schemas & `docs/mcp.md`); Declined (v3 ruling: do not parse arbitrary file paths from freeform `task` prose).

### 2026-12-09 · CritBench · CAR · estimates: a worktree and the main checkout refused, a plain clone accepted
- Build: 0.1.0-dev (commit not readable: `go version -m` on the installed binary returned no vcs.revision)
- Call: `skeptics_estimate`, mode car, three times, zero LLM calls: a worktree and the main checkout
  (`diff HEAD~1..HEAD`) were both refused; a plain clone (`diff df3097fc..a37bda0f`) was accepted.
- Findings: none (no review ran).
- Context: the owner moved worktrees from `C:/tmp` into `workspace/worktrees/` on 2026-12-08 so they sit inside the
  `--root` allowlist. That clears blocker 1 of the 2026-12-08 entry and exposes a third.
- Blocker 3, worktree gitdir: `repo C:/Users/Calabe Davis/workspace/worktrees/critbench-worktree-home` →
  `[trust_boundary] .git gitdir ".../ttrpg_combat_sim/.git/worktrees/critbench-worktree-home" escapes repo root`.
  **Pushback: this refuses every linked worktree by construction.** A worktree's `.git` is a file that always points
  into the main repo's `.git/worktrees/<name>`, outside the worktree folder. Both folders are inside the allowlisted
  roots here. Suggest checking the gitdir (and its `commondir`) against the `--root` allowlist, not against the
  worktree folder.
- Blocker 2 still stands: the main checkout is refused for `core.hookspath` (same text as 2026-12-08), so today no
  checkout of CritBench, main or worktree, can get a CAR review.
- Tool friction: same as before, one boundary reported at a time, so the next refusal showed only after the
  worktree migration was done.
- Suggested change: (1) gitdir/commondir within the root allowlist passes; (2) the hooksPath fix from the 2026-12-08
  entry; (3) report all trust-boundary violations in one estimate.
- **User-side workaround found (works):** a plain local clone of the branch,
  `git clone --branch <branch> <main checkout> workspace/worktrees/critbench-<name>-review`. Its `.git` is a real
  directory inside the folder (clears blocker 3) and a clone does not copy `core.hooksPath` (clears blocker 2;
  `git config --get core.hooksPath` exit 1). `skeptics_estimate` on it, `diff df3097fc..a37bda0f`, was accepted: CAR,
  read-only, scope tier large, 53 diff files / 238,461 bytes, 6 reviewers selected. The cost is a second copy of the
  repo to make and delete per review, and the reviewer then reads the clone, not the worktree the author edits.
  That the workaround is needed at all is the finding: the trust checks block both normal ways of checking out
  this repo and push the user into a third.
- Estimate friction: the default cap of 6 dropped `state-data-integrity` and `concurrency-distributed`, both
  matched by signals; `api-integration-contracts` did not match although the diff changes what `/validate` and
  `/submit` return. The review was started with `max_reviewers` 8 (job `rev_887b22708e7d8bcfb27f6d26521bcff0`);
  its results go in their own entry.
**Resolution:** Fixed (M10 `7ae3db1`: linked git worktree support under `--root` allowlist, `core.hooksPath` neutralization, aggregated trust-boundary violation reporting, VCS build SHA in `skeptics version`; M11: HTTP route/handler signals added to `api-integration-contracts.yaml`).

### 2026-12-08 · CritBench · CAR · diff (#672 slice 3, commit 3-C), refused before review
- Build: 0.1.0-dev @ 1a0e3f3
- Call: `skeptics_estimate`, mode car, `diff df3097fc..a37bda0f`. Zero LLM calls; both attempts refused.
- Findings: none (no review ran).
- Blocker 1, root allowlist: `repo C:\tmp\672` → `[trust_boundary] path "C:\\tmp\\672" is outside configured
  --root allowlist`. Expected given the `--root` flags; the project keeps its worktrees in `C:/tmp`. Where worktrees
  should live is the user's side, pending the owner's call.
- Blocker 2, hooksPath: `repo C:\Users\Calabe Davis\workspace\ttrpg_combat_sim` (inside the roots) →
  `[trust_boundary] forbidden git config core.hookspath in ...\.git\config`. **Pushback: this is too strict.** The
  repo sets `core.hooksPath=.githooks` on purpose (its pre-commit compile gate), and every worktree shares that config,
  so no checkout of this repo can ever get a CAR review. The commands a CAR review needs (`git diff`, `show`, `log`,
  `ls-files`, `cat-file`) run no hooks; hooks fire on commit, merge, checkout, rebase and push. If skeptics only reads,
  hooksPath is harmless. If it does run a hook-firing command (for example a checkout while staging), the fix belongs
  there: run git with `-c core.hooksPath=<empty dir>` (or `/dev/null`) for every invocation, which neutralises hooks
  whatever the config says, instead of refusing the repo.
- Tool friction: the error names the config key but not the reason or a way through; a user cannot tell if a flag,
  a trusted-config allowance, or a repo change is expected. The two boundaries are reported one at a time (the root
  check fires first), so fixing one reveals the next.
- Suggested change: (1) override hooks per invocation instead of refusing `core.hooksPath`; or at least allow it via
  trusted config, with the refusal text naming that option. (2) Run every trust-boundary check and report all
  violations together. (3) `skeptics_estimate` is a good preflight; say so in docs/mcp.md.
**Resolution:** Fixed (M10 `7ae3db1`: `core.hooksPath` neutralized per invocation + all trust-boundary violations aggregated; M11: `skeptics_estimate` documented as a fast zero-LLM preflight check in MCP schema & `docs/mcp.md`).

### 2026-12-08 · ED DM Helper · BAR · spec (A8 time, rest and Legend, section 2 only, third review)
- Build: 0.1.0-dev @ 1a0e3f3
- Call: skeptics_start_review + skeptics_get_review, mode bar, provider claude, 7 charters chosen by me
  (intent, ruleset, anti-sprawl, hostile generalist, state integrity, rules interactions, product UX),
  rules = the project's rulings.md, a task text scoping the review to one section; 9m 02s; no cost shown.
- Findings: 15 total (9 findings, 3 concerns, 3 observations) / 10 acted on in the spec / 1 pushed back /
  0 noise / 4 routed to the owner as decisions (A-001, A-002 partly, A-003, A-012, A-015).
- Pushback: A-011 (concern) recommends confirming a days-box value above a small number. Rejected:
  undo at the tip already covers a typo, a confirm taxes every multi-day pass, and the owner's
  decision 14 is about removing friction from moving time. Recorded as D34 in the spec.
- Good: A-001 was the real catch (a multi-day rest skips the intermediate mornings' waking tests,
  contradicting the spec's own test list and an owner decision). Seven reviewers converged on it. Stage 3
  correctly stopped several recommendations that would have re-litigated owner decisions (D18, decisions 14
  and 15) and routed them to the owner instead; that is exactly the behaviour I want.
- Missed: nothing I found afterwards. Its own blind-spot list was honest (no workspace access in BAR,
  so the stored GameTime value went unverified; I checked it).
- Tool friction: a 120 s get_review long-poll is moved to the background by the host, then completes with
  a "still running" payload, so the background notification looks like a result but is not one. Several
  merged findings carry `target_text_only` though their evidence quotes the target text directly (A-005's
  rationale says so itself); the basis label and the adjudicator disagree. A-010 and A-013 recommend a
  `grep` the BAR reviewer cannot run; fine as a hint, but label it "for the author".
- Suggested change: when the job is still running, have get_review return within the host's tool timeout
  (cap wait_seconds at ~100 for Claude Code) so it never gets backgrounded. Re-derive evidence basis after
  merging rather than inheriting the weakest source's.
**Resolution:** Addressed via guidance (M11: constant-backed `wait_seconds` `<= 90` guidance for Claude Code in `next_action`, schema, and `docs/mcp.md`); Fixed (M11: no-tools Stage 4 merge-hygiene rule + `"For the author: "` verification-hint prefix); Declined (v3 ruling: keep BAR conservative `any` provenance guard).

### 2026-12-08 · ED DM Helper · BAR · plan (A8 part 1, the clock and the new day, about 2540 lines)
- Build: 0.1.0-dev @ 1a0e3f3
- Call: skeptics_start_review + skeptics_get_review, mode bar, provider claude, 7 charters (intent,
  ruleset, anti-sprawl, hostile generalist, test integrity, state integrity, concurrency), scope tier
  standard, panel cap 6; 12m 27s. The first attempt died on a provider login timeout (the owner re-ran
  /login); the error named the cause clearly.
- Findings: 24 total (11 findings, 10 concerns, 3 observations) / 19 acted on in the plan / 2 pushed
  back / 1 noise / 2 routed to the owner (A-012 undo after a correction; the new words A-015 needs).
- Pushback: A-020 (GameTime missing from other publish paths): every other `Update{` literal in
  `game/` and `web/` is `Resync: true` (connections.go:131, manager.go:61, :341, :422,
  undo_offer.go:154, live.go:961), which reloads from a snapshot that carries GameTime, so no publish
  resets the clock. Noise, not a bug. A-023 (the next morning computed in restDays and in the commit
  block): both derive from the same day and day count; a shared helper would add a return value for
  no failure. Kept as is.
- Good: A-004 was a real, reachable bug in my plan: an empty days box meant one night's rest that
  resets every character, contrary to my own PD6 text. Seven charters converged and Stage 3 caught that
  the `*int` fix most proposed would not close the empty-box path. A-003 (multi-day only against an
  in-place fake) and A-013 (the follow-on rest nested in the start's handle, sharing its panic
  recovery) were both correct and changed the design. A-015 was right that change lines enumerate
  fields (`edits.go:187` to `:224`); it could not see that, and said so honestly as Tier 2.
- Missed: that adding a change line grows `flagFields`, which feeds the R52 room budget; I found it
  while writing the fix.
- Tool friction: ten of the 24 items hinge on code the BAR reviewer cannot see (Tier 2 "depends on
  unseen code"); each costs the author a grep that the tool could have flagged as a single "verify
  these against source" checklist instead of ten separate concerns. Verification hints were good and
  saved time.
- Suggested change: group target_text_only concerns that share a verification step ("grep X") into one
  checklist item, and in plan reviews, say per finding whether the fix changes a test, the design or
  only prose, so the author can triage faster.
**Resolution:** Fixed (M11: `Verification Hint` promoted directly under `Location` in Markdown reports for rapid triage); Declined (v3 ruling: no per-finding `test | design | prose` Stage 4 schema enum).

### 2026-12-09 · DOGMud · BAR · spec (quest actions done early, about 260 lines)
- Call: skeptics_start_review + skeptics_get_review, mode bar, provider claude, 4 charters (intent,
  anti-sprawl, hostile generalist, test integrity), scope tier small, timeout 15m; 7m 27s.
- Findings: 14 total (5 findings, 3 concerns, 6 observations) / 10 acted on / 3 refuted / 1 partly
  accepted.
- Pushback: A-006 (the holds-quest gate contradicts Plan 2's early-kill promise): quest 33's
  early-kill triggers already require `33-start` (`33-hold_the_wash.yaml:100`, `:128`), so the quest
  is held. A-012 (remembered tokens survive backward resets): `GiveQuestToken` only moves forward
  (`IsTokenAfterOnPath`, `characters/quests.go:166`). A-007's resume half: a resumed `start` grant
  still chains `quest_granted` (`bridge.go:201`), so the step start runs. A-014 partly: keying by step
  is right for alternative triggers (look dewey or look guide); I kept it and added a content check.
- Good: A-001 was the real catch. The nested design would have stranded remembered steps when the
  depth limit trips mid-burst, which is the exact bug the feature fixes. Four charters converged, and
  Stage 3 named the re-entrancy guard a flat loop needs. That changed the design and dropped worst-case
  depth from 9 to 3. A-008 (replay runs with the step start's context) produced a cheap loader rule
  I would not have written.
- Missed: nothing I found later.
- Tool friction: the three blind spots it listed (quest 33 conditions, the resume path, PushDepth
  propagation) were each a one-line grep, and two of them refuted findings. Same pattern as 12-08.
- Suggested change: when a finding's truth hinges on a named file and line the spec cites, put
  "verify: <file:line>" first in the finding, so the author can kill or confirm it before reading the
  scenario.
**Resolution:** Fixed (M11: `Verification Hint` promoted directly under `Location`, before `Finding`/`Evidence`/`Failure Scenario`).

---

## v4 (M12 — `#16`)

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
**Resolution:** Fixed (M12: optional `coverage_audit.unanswered_task_questions` rendered up front between `## Run Metadata` and `## Triage Summary`); Declined (v4 ruling: do not execute repo tests or mutation runs inside Skeptics).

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
**Resolution:** Fixed (M12: 6-tier diff-priority CAR staging placing exact diff-touched files first and repo source ahead of repo-wide docs, plus sanitized rule `DisplayPath` and two-sided `report.RewriteRuleAliases` across Markdown reports); Declined (v4 ruling: no language-specific import-graph staging parser).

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
**Resolution:** Fixed (M10 `7ae3db1`: linked git worktree support & `core.hooksPath` neutralization; M12: Stage 3 self-reference and duplicate auto-repair in `related_finding_ids` with O(1) warnings).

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
**Resolution:** Fixed (M10 `7ae3db1`: linked git worktrees accepted directly in CAR; M11 `9078890`: `Verification Hint` promoted directly under `Location`); Declined (v4 ruling: do not read diff files outside configured `--root` allowlist).

---

## v5 (M13 5874810 & M14 #19)

### 2026-12-10 · ED DM Helper · BAR (failed twice in Stage 4) · spec (A9 Part 1: battlefield grid, backdrop, pan/zoom & terrain, 130 lines)
- Build: 0.1.0-dev @ 23262da-dirty (`23262da7b4fe69d570553fc739ae90cc48afc264`, `vcs.modified=true`)
- Call: Two back-to-back `skeptics_start_review` calls, `mode: "bar"`, `targets: ["docs/specs/2026-12-10-a9-part1-battlefield-grid-design.md"]`, `rules: ["docs/foundation/2026-10-24-ed-dm-helper-mvp.md", "docs/foundation/rulings.md"]`, default profile/provider, 6 charters auto-selected.
  - Run 1 (`rev_5b1943cb3c5146d37c22e113afdb5e6c`): ~8m wall time; Stages 1–3 completed normally, then failed in Stage 4 with:
    `[internal] stage4 adjudicator failed validation after repair retry: semantic validation failed (stage4): findings[4].title exceeds 120 rune limit (128 runes)`
  - Run 2 (`rev_00622bb550a0a9883d851b230cdf6593`): ~8m wall time (~465s+); Stages 1–3 completed normally (6/6 reviewers), then failed in Stage 4 with the exact same class of error:
    `[internal] stage4 adjudicator failed validation after repair retry: semantic validation failed (stage4): findings[4].title exceeds 120 rune limit (137 runes)`
- Findings: 0 delivered (both runs threw away all 6 reviewers' Stage 2/3 work at the finish line because of an 8–17 rune title overrun on a single Stage 4 finding). Fell back to two blind `research` subagents to complete the BAR.
- Tool friction:
  1. **Hard-failing the entire 8-minute pipeline on a cosmetic field length (`title > 120 runes`):** Losing 6 reviewers' full Stage 2/3 work and ~16 minutes of wall time + token spend across two runs because `findings[4].title` was 128 or 137 runes instead of ≤120 is brutal.
  2. **Repair retry did not fix a trivial length violation:** Even after the repair retry, the adjudicator still emitted 128 runes (run 1) and 137 runes (run 2) on `findings[4].title`, suggesting either the repair prompt isn't surfacing the exact offending field + current rune count + limit clearly enough, or the LLM struggles to count exact runes when rewriting a title.
  3. **No partial/fallback artifact saved on Stage 4 failure:** Nothing was written to disk when Stage 4 failed, so none of the Stage 2/3 reviewer findings could be inspected or salvaged.
- Suggested change:
  1. **Deterministic post-processing instead of hard-fail for soft length limits:** For cosmetic limits like `title` (120 runes), deterministically truncate/normalize at a word boundary with `…` (and emit a warning in report metadata) rather than failing semantic validation and discarding the entire review. Reserve hard semantic-validation failures for structural/integrity invariants (missing required IDs, broken citations, provenance violations).
  2. **Strengthen repair feedback when a length check does fire:** Include the exact offending value, its measured rune count, and the hard limit in the repair prompt (e.g., `findings[4].title is 137 runes (max 120): "..." — shorten by at least 17 characters`).
  3. **Optionally raise the title rune cap slightly (e.g. 160 runes)** or keep 120 as a soft prompt target with deterministic truncation at 120.
**Resolution:** Fixed (M13 5874810: Stage 4 word-boundary soft title truncation with `…` and O(1) warning instead of hard-failing semantic validation).

### 2026-12-10 · DOGMud · CAR · diff (touch plan 3b-0a, 55 files, ~3.1k insertions)
- Build: 0.1.0-dev @ 23262da-dirty
- Call: `skeptics_start_review` mode car, repo = a linked worktree under `workspace/worktrees`,
  diff `da0176c49..HEAD`, rules = the plan and the spec, a task naming six risk areas, timeout 15m.
  6 charters, scope large, 8m 01s. Warning: staging cap (500 files) hit before
  `internal/characters/effective_stats.go`.
- Findings: 8 total / 7 acted on / 1 pushed back / 0 noise. All 8 verified against source by a fix
  agent before any change; each fix has a test shown to fail without it.
- Pushback: A-005 ("deck Sell pile ref can fall through to bandolier/bag copies") is real but
  intended: the owner ruled the same day that a button press acts like typing its line, and typing
  the name twice reaches the same copies (`sellFindItemInChar` falls through pack, bandolier,
  bag). The review could not know that ruling, since it was in memory and not in the plan. Fair miss.
- Good: A-001 (the bag finder silently widened typed `@<uuid>`) was exactly the risk area 1 I
  named and the reviewers found it with a precise master-vs-branch comparison. A-002 (`%p` heap
  address in a client-visible key) I had not considered at all; the reviewers' rejection of the
  UUID-key fix (it would break the SameStack invariant) was correct and saved a wrong fix. A-004
  (epsilon vs rounding) came with a concrete boundary pair that reproduced. A-007 proved real: the
  fix agent swapped two marks and the golden still passed.
- Missed: nothing found since, but the branch's own guard test (`bauble_finder_view_guard_test`)
  broke mid-build and was caught by tests, not review; the review ran after, so no signal there.
- Tool friction: the report saved into the reviewed worktree (`skeptics-reviews/`, untracked); in
  DOGMud a prior session committed two such reports by accident, and they later showed up as
  unexplained deletions in the main checkout. Blind spot "baubles.ItemIsHotIn not staged" was due
  to the staging cap; a diff this size touches `internal/characters`, so the 500 cap starved the
  package the riskiest finding (A-006) lived in.
- Suggested change: (1) an option to write the saved report outside the repo (a scratch dir), or
  default to a gitignored path and say so; (2) when the staging cap is hit, prefer files in the
  packages of the diff's changed files over other repo files, and list in the report which
  finding's evidence was cut by the cap.
**Resolution:** Fixed (M13 5874810: `focus_paths` + 7-tier CAR staging; M14: optional `report_dir` override while keeping in-repo `skeptics-reviews/` default).

### 2026-12-09 · ED DM Helper · Plan CAR (second pass) · plan (A8 part 2, revised, 3,194 lines)
- Build: 0.1.0-dev @ d5b8be3
- Call: `skeptics_start_review` mode auto + `repo` + access read-only (Plan CAR again, BAR still
  impossible at this size), rules = the spec and the first pass's report, task naming the
  revision's new pieces. 6 charters, scope large, 12m 41s. Staging cap hit again (500 files,
  stopped before `internal/view/battle_test.go`), so `internal/web` and `internal/view` unstaged.
- Triage done: 15 fixed, 1 mostly fixed (A-017: Go `case` lists cannot read a slice, so two switch
  sites still name the kinds), 1 pushed back (A-015: its fix, the hub overwriting a drifted sheet
  from the ledger, would hide the very bug that causes the drift; the hub fails loudly instead).
  A-008 was a second compile break (`events` redeclared at `hub.go:507`). 0 noise.
- Findings: 17 total (11 findings, 4 concerns, 2 observations). Two verified by
  me at once: A-001 (the plan declares `Hub.active` with a bool return; `presence.go:61` already
  declares it with two, so Task 3 would not compile) and A-002 (a DM's save of a submitted
  character's sheet posts no Legend and stores 0/0, which the join's starting entry then freezes:
  silent, permanent Legend loss). Both are high value; neither the author, the first pass, nor my
  spot check caught them. A-004 (three plan decisions departing from spec D27 filed as "taken
  without asking") was right and became a question to the owner.
- Good: passing the first report as a rule file and naming the revision's new pieces in `task`
  worked: no item repeated the first pass, and the review went straight at the new mechanisms.
- Tool friction: the same staging cap blind spot as the first pass, on the same layer; the
  adjudicator lists it as a blind spot each time but the run cannot be told to stage `internal/web`
  first.
- Suggested change: a `stage` (or `focus_paths`) parameter that is staged before the fill, so a
  plan that names `internal/web` files gets them.
**Resolution:** Fixed (M13 5874810: explicit `focus_paths` / `--focus` Tier 1 pinning and automatic Plan CAR target-cited seeding).

### 2026-12-09 · ED DM Helper · BAR refused, Plan CAR · plan (A8 part 2, Legend ledger, 2,877 lines)
- Build: 0.1.0-dev @ d5b8be3 (the version Calabe restarted onto this afternoon)
- Call: (1) `skeptics_start_review` mode bar, target the plan, rules the spec and rulings.md: started,
  then the first `skeptics_get_review` returned "[validation] primary evidence
  (targets/01-...md) exceeds inline budget of 262144 bytes". The plan file is 166,761 bytes
  (`wc -c`), so the budget is spent on something more than the file's own bytes (line numbering?
  the rules folded in?), and the error does not say which. (2) Retried mode bar with access
  read-only: "[isolation] access policy "read-only" is forbidden in BAR mode". (3) Fell back to mode
  auto with `repo`, access read-only, which selects Plan CAR. That breaks the owner's rule (BAR for
  plans), so this plan never had a blind review.
- Plan CAR run: provider claude, 6 charters (ruleset-compliance, intent-requirements,
  architecture-anti-sprawl, hostile-generalist, test-integrity, state-data-integrity), scope large,
  11m 54s. Warning: staging stopped at the 500-file cap before `internal/view/leak_test.go`, so
  all of `internal/web` was unstaged, the layer half the plan's tasks change.
- Findings: 16 total (9 findings, 4 concerns, 3 observations) / 15 acted on / 1 partly pushed back
  / 0 noise.
- Good: A-001 was high value and verified: the plan's per-hub ledger cache is never evicted, and
  `claimDraft` (`store/characters.go:598-608`) lets a withdrawn draft join another campaign of the
  same system, so a returning character's sums go stale and its edits and awards fail until a
  restart. Neither the author nor my spot check caught it. A-002 (two undo predicates that can
  disagree), A-003 (no test of the note-privacy cases), A-004 (no link to owed awards while a later
  session is open) and A-012 (leak hides that pass if the publish silently fails) were all real.
- Pushback: A-015's second half (make `checkResult` accept the ledger event kind explicitly): the
  DMs audience it borrows is accurate (DMs may read every entry, spec 3.3) and the hub strips the
  event before publishing, so the change adds a special case for no gain. The constructor
  unification in the same item was taken.
- Calibration: A-005 was rated medium confidence because "whether the fallback is taken depends on
  what the page already has". It was certain: the award page uses the account layout, which loads
  no script (`ui/account.templ:6`). A-010 to A-013 were concerns only because web was unstaged;
  all four checked out once read.
- Missed: R52's measuring test (`threads_pool_test.go:100`) only logs the room left and never fails
  on a changed figure, so the plan's "the test checks the size" step was unfounded; the author
  found it while fixing A-009.
- Staging: the cap fell alphabetically before `internal/web`, the package the plan touches most.
  Staging the files the target names (paths and `file:line` references) first, then filling to the
  cap, would have kept it.
- Tool friction: (a) the size refusal arrives on the first poll, not at `start_review`, so a job
  id is issued for a review that can never run; validate the budget at start. (b) The message
  names a budget the target alone does not reach (167 KB file, 256 KiB budget): report the measured
  size and what it counts. (c) A large plan has no BAR path at all: inline refuses it and read-only
  is forbidden. Plans in this project run 2,700 to 2,900 lines; part 1's passed, part 2's did not.
- Suggested change: check the inline budget in `start_review` and in `skeptics_estimate`; say the
  measured bytes and their makeup; offer BAR a chunked inline mode (each reviewer sees the whole
  plan in sections, or the plan is split by `### Task` headings with the header and contract
  repeated in each chunk), or allow read-only access to the named targets only, which keeps BAR
  blind to the rest of the repo.
**Resolution:** Fixed (M13 5874810: Plan CAR target-cited seeding + `focus_paths`; M14: `512 KiB` default inline budget + fail-fast exact per-role byte breakdown in `skeptics_estimate` & `skeptics_start_review`); Declined (v5 ruling: no chunked BAR splitting or BAR `read-only` mode).

### 2026-12-09 · DOGMud · CAR · code diff on a git worktree (quest early actions plan 1, PR #1028)
- Call: skeptics_start_review, mode car, repo = the worktree, diff origin/master...HEAD, provider
  claude, 6 charters, scope tier large, timeout 15m; 6m 12s. First run after the owner's worktree fix:
  the gitdir trust-boundary refusal is gone, the worktree was accepted.
- Findings: 4 total (2 findings, 2 concerns) / 2 acted on / 1 refuted / 1 not acted on.
- Pushback: A-002 (the same-turn skip has only mock coverage, no test through quest 28): wrong,
  `TestQuest28Early_LookHandsBeforeTheBareLook` loads quest 28 from YAML and asserts the hands paragraph
  is absent and Dewey's lines play. The report itself says staging stopped at the 500-file cap before
  that file. Its fix (capture output in the smoke harness) asks for helpers spineWalk does not have.
  A-003: mirroring the two SKILL.md copies is the project convention; enforcement is in one place.
- Good: A-001 (the search_at half of the rule untested) and A-004 (own-turn tests could pass vacuously
  at turn counter 0, where an unstamped token also reads 0) were both real; the new search test fails
  with search_at dropped from the rule. Both cheap. Adjudication kept severities honest (low).
- Missed: nothing I know of; earlier source reviews had already found the real bug (a grant dropped
  with a skipped actor line), fixed before this run.
- Tool friction: (1) the 500-file staging cap cut off the very packages under review (questengine,
  quests) while it staged unrelated files up to `characters/wear_slot_golden_test.go`, and the A-002
  error came straight from that. Staging should start from the files the diff touches and their
  package siblings, then widen. (2) The saved report landed in the worktree as an untracked
  `skeptics-reviews/` folder; easy to commit by mistake.
- Suggested change: stage diff-touched packages first under the cap; when a finding's claim depends on
  an unstaged file, say "not staged" in the finding itself, not only in Blind Spots.
**Resolution:** Fixed (M12 401adfa / M13 5874810: 6/7-tier diff-priority CAR staging; M14: optional `report_dir` override).

### 2026-12-09 · CritBench · CAR (plan) on a git worktree · plan (#672 slice 4, typed verdicts for a builder)
- Call: a BAR run was killed mid stage 3 by the MCP restart for the worktree fix. Re-run: skeptics_start_review,
  mode auto with `repo` = the worktree and a plan target, so Plan CAR; rules = two specs and CLAUDE.md; 6
  charters, standard; 12m 00s. The worktree was accepted (the fix works here too).
- Findings: 18 total (9 findings, 7 concerns, 2 observations). I verified A-001..A-004 and A-006 against source;
  all held. All 18 sent for revision; none refuted so far (dispositions pending the revision's source reads).
- Good: Plan CAR with source was far better than the BAR on the sibling plan: 11 of 18 verified_source, with
  file:line evidence that checked out (card.rs:217 sends every cantrip to OffList, so the plan's W6 test could
  never reach its target; RECHOOSE_ON_REST's identity read in swap.rs; an option-level fold that would grey a
  legal second Magic Initiate in the builder). A-004 is a real player-facing regression a text review could not
  have found.
- Friction: staging hit the 16 MiB cap ("stopped ... before level_5.rs") and never staged lower.rs, the file
  behind A-010 and two blind spots. Same complaint as the DOGMud 500-file cap: stage the files the plan cites (it
  has a facts table full of file:line) before alphabetical filler like the spell tables. The saved report again
  lands as an untracked `skeptics-reviews/` folder in the worktree.
- Suggested change: for Plan CAR, seed staging from every path the plan and its rules cite; say "not staged" in
  the finding itself.
**Resolution:** Fixed (M13 5874810: automatic Plan CAR target-cited file & multi-segment directory seeding into Tier 2; M14: optional `report_dir` override).

### 2026-12-09 · DOGMud · CAR (plan) on the main checkout · plan (quest early actions, plan 2: content opt-ins)
- Call: skeptics_start_review, mode auto, `repo` = main checkout, targets = the plan and its spec; 6 charters,
  standard; 7m 39s. Staging hit the 500-file cap at `_datafiles/world/default/items/...`, so NONE of the 14 quest
  YAML files the plan cites by file:line, and no Go under internal/questengine or questloop, were staged.
- Findings: 15 (10 findings, 4 concerns, 1 observation). Applied 12 (A-001 to A-012, A-015, parts of A-013);
  A-014 kept as a recorded decision; A-013 partly refuted.
- Good: A-001 was a real wrong player line (a "once a scout is down" promise that fires after a scout was
  already remembered) caught from the plan's own facts table, and the test locked it in. A-012 was the best
  finding: it pointed at questloop's existing grant index (World.External) instead of my regex scan, and that
  made the guard a boot-time rule; the unify rule would have demanded it. A-011 (plan 1's pinned test fails
  under Task 1) was right even though the test file was not staged. A-002 (go test -overlay cannot reach YAML
  read at runtime) was correct and sharp. A-004 (PATCH_NOTES) and A-009 (--merge) were cheap SOP catches.
- Pushback: A-013's "plan 1 pins 17" read the plan 1 doc, not master: master pins 16 (`early_quest28_test.go:149`).
  A-013's 41+56 double-count worry: memory is per token, two quests' tokens are independent. A-012's extension
  (JS GiveQuest, grantsQuest) was a guess: `grep "PreGranted: *true"` shows only the tree and the engine's end step.
- Missed: none of the reviewers checked the test event sequences against the YAML (they could not: not staged);
  I found a wrong token list in my own quest 32 test (it asserted `32-sized_up` remembered) by grepping grants.
- Friction: the 500-file cap staged default-world item YAML (not even this world) before the files the plan
  cites. Same theme as the two entries above. The report landed untracked in `docs/superpowers/plans/
  skeptics-reviews/` of the main checkout.
- Suggested change: seed staging from every path in the targets' facts tables and Files lists, then the rest;
  skip `_datafiles/world/default/` when the targets only cite `world/dogmud/`.
**Resolution:** Fixed (M13 5874810: automatic Plan CAR target-cited seeding into Tier 2 ahead of unrelated repo filler; M14: optional `report_dir` override).

### 2026-12-09 · DOGMud · CAR (code) on a worktree · diff origin/master...HEAD (quest early actions, plan 2 build)
- Call: skeptics_start_review, mode car, `repo` = the worktree, target `diff:origin/master...HEAD`; 6 charters,
  large tier; 7m 38s. Staging again stopped at the 500-file cap (`tools/playtest/goals/...`), so behaviortree,
  hooks and usercommands were not staged; the review said so in its blind spots, which helped.
- Findings: 13 (5 findings, 5 concerns, 3 observations), all low. Applied 9: A-001 (with the owner's ok),
  A-002, A-003, A-004, A-005, A-006, A-009, A-012, plus the plan note. Left A-007, A-008, A-010, A-011, A-013.
- Good: A-004 (bursts print "go do X" then "X done"; tests only check set membership) pointed at the right
  family. A hands-on playtest found the same thing at the same time, and worse: the NPC's stale speech and hint
  printed after the burst. That became an owner ruling and an engine order change. A-003 (an assertion on a
  phrase only a hint carries, so it can never fail) was a sharp catch that a test-integrity charter exists for.
  A-006 was right once I checked: flashbang and toxic flask throw too, so "your firebomb throw counts" lied.
  A-009 was right, and I proved its point by removing the guard: the new negative test failed.
- Pushback: A-008 (rule over-refuses when another step in `has` is not tree-granted) is speculative for shipped
  data and the fail-closed rule is what the plan chose; A-010 asked for a cross-package test of tree PreGranted
  that the plan's facts table already pins by grep. A-007's "resume may not raise quest_granted" is a fair
  question, left as is: the test covers the engine's door, not the resume path.
- Missed: no reviewer saw that the conversation layer prints the NPC's reply and hint AFTER topic_heard's quest
  lines (talk.go `play`); that took the live seat. The test helper that drains queued messages walked a heap's
  backing array out of delivery order; nobody flagged it (I found it writing the order test).
- Friction: report lands untracked as `skeptics-reviews/` in the worktree root, easy to commit by accident.
- Suggested change: for a code diff, stage the callers of changed functions (one hop) before unrelated files;
  the talk.go ordering would have been in reach.
**Resolution:** Fixed (M12 401adfa / M13 5874810: diff-priority staging + `focus_paths`; M14: optional `report_dir` override); Declined (v5 ruling: no one-hop AST call-graph staging per M13 §5).

### 2026-12-09 · DOGMud · Plan CAR on a spec · touch 3b (More, Items, Companions, storage, wide decks)
- Call: skeptics_start_review, mode auto (became car), `repo` = main checkout, one spec target, rules = parent
  spec, CLAUDE.md, coverage.yaml; 6 charters, standard tier, timeout 15m; 8m 37s. Staging stopped at the 500-file
  cap on `_datafiles/world/default/items/...` again, so storage.go, throw.go, layout.go were not staged.
- Findings: 15 findings, 3 concerns, 1 observation. Applied 17 in some form. Verified against source first:
  the five "Companions and Pets" coverage rows (A-003, exact lines right), the blank Target cell handed to 3b
  (A-010, right: a real open owner decision I had missed), D35 still naming HintUntilLevel (A-014, right).
- Good: A-001 (More stays reachable asleep, so People/Stealth lists would leak who is in the room against
  R22) was the best catch: high severity, real, and it knew hiding More whole would also hide Wake's home.
  A-016 (Take out bound to a slot number that shifts when a slot empties) was marked a concern for lack of
  source; I confirmed it in storage.go (`GetSlots` order). A-018 also right: `storage add` reaches the
  component bag, so my "pack only" was wrong.
- Pushback: A-015's "focused quest narrows 'any active quest'" was wrong: GetFocusQuestId falls back to any
  in-progress non-secret quest (quests.go:565-580). A-009 had already been fixed before the run finished (the
  reviewers read an earlier draft).
- Missed: nobody asked whether worn items should stack (they cannot: Remove names one slot); I found it drawing
  the mockup.
- Friction: same staging cap theme; the report lands untracked in `docs/superpowers/specs/skeptics-reviews/`.
- Suggested change: seed staging from every file:line the target's facts table cites before anything else.
**Resolution:** Fixed (M13 5874810: automatic Plan/Spec CAR target-cited seeding into Tier 2; M14: optional `report_dir` override).

### 2026-12-10 · DOGMud · Plan CAR on a plan · touch 3b-0b (Wake, The Void's start exit, coverage rows)
- Call: mode auto (became car), plan target, rules = the spec only (no source files passed, unlike 12-09),
  6 charters, standard tier, timeout 15m; 6m 42s.
- Findings: 8 findings, 1 concern, 1 observation; took 9, pushed back on 1.
- Good: A-002 (the Void tests asserted "once" on one of three ways in and never finished onboarding, which
  is the path the exit rewrite could break) was the most useful catch. A-003 (the helper's comment told 3b-1
  to put Rest and Sleep where they would come forward into the stand cell) found a real contradiction
  between spec 1.2 ("its first") and section 2's ordering. A-007 (moving the wake row to a pending plan
  calls a shipped button unbuilt) right. A-008 (no press of an old Wake id while Stand shows) right.
- Pushback: A-001 (Wake missing on the Map tab) is consistent with built behaviour: the Map grid has never
  shown Stand while seated either; the finding read mapCells but did not ask what Stand does there.
- Missed: nothing I found later. The fact table's Go claims went unchecked (its own "unanswered" section
  says so), because I passed no source files as rules this time.
- Friction: the staging cap again (500 files, cut at world/default/mutators), so G1-G8 and G10-G17 were
  "target text only". The report says this honestly in its blind spots, which helped. Lesson for callers:
  pass every file the fact table cites as rules, as I did on 12-09.
- Suggested change: when a plan has a facts table with file:line cites, stage those files first
  automatically; it would have turned A-009 from a concern into a verified finding.
**Resolution:** Fixed (M13 5874810: automatic Plan CAR target-cited seeding from facts tables into Tier 2).

### 2026-12-10 · DOGMud · CAR on a branch diff · touch 3b-0b build (Wake, The Void's start exit)
- Call: mode car, diff `cacc56b08..HEAD`, rules = the plan + 5 source files, 6 charters, large tier,
  timeout 15m; 4m 41s.
- Findings: 1 finding, 4 concerns, 2 observations; took 3, verified-and-dropped 2, noted 2.
- Good: A-001 (the test Void's start exit looped back to -1, so "the player is not moved" could not
  fail) was exactly right; I proved it by deleting Go's `return`: the old test passed, the fixed one
  fails. A-002 (Wake's no-edge check could not fail without a cast at risk) right; a seated sleeper
  is the case where it bites. A-003 (decline route not walked through the exit) cheap and useful.
- Dropped after checking: A-004 (`command_issued` now says `go`): no quest or room trigger keys on
  command `start` (the only hit is a `28-start` token). A-005 (the shipped Void might be dark): the
  live playtest on this branch showed "Exits: start" to a new character; a 30-second grep or the
  playtest log would have settled it, but neither is staged.
- Missed: nothing found later. Coverage rows went unreviewed (its own blind-spot list says so).
- Friction: the report lands in a `skeptics-reviews/` folder at the worktree ROOT, which I then
  move into the repo's docs; the 500-file staging cap again.
- Suggested change: a `report_dir` argument, so the caller names where the report goes.
**Resolution:** Fixed (M14: optional `report_dir` override on `skeptics_start_review`/`skeptics_review`).

### 2026-12-10 · DOGMud · Plan CAR on a spec · private stack-identity exploit fix
- Call: mode auto (became car), spec target, rules = 8 source files, 5 charters, small tier,
  timeout 15m; 7m 48s.
- Findings: 8 findings, 3 concerns, 4 observations; took 11 in some form, dropped 2, noted 2.
- Good: A-001 was the best catch of the day: my "guard lists every field" design was tautological,
  since nothing tied the list to the code. Moving the reflection walk INTO the identity function is
  clearly right. A-005 (deciding the craft-round exception from live aging config would let a later
  content change reopen the exploit) was subtle and real; it also correctly rejected the obvious
  alternative because CraftedRound 0 means "never ages". A-002 found a real nil-vs-empty slice in
  SetAdjective. A-009 (take-out acquires first and ignores the removal result) right.
- Dropped after checking: A-011 (auction lots may clone a non-twin): a player auction is one item;
  only seized lots have counts. A-010 partly: nothing assigns DropChance at all.
- Pushback: A-006 recommends "deploy on merge"; the owner had already ruled to wait, a ruling the
  reviewers could not see. A-007's "key changes in place" applies equally to Uses, compared today.
- Missed: nothing found later.
- Friction: the 500-file cap again (cut at world/default/mobs); 6 of the facts it could not check
  were in files I could have passed as rules. My lesson: pass every file the facts table cites.
**Resolution:** Fixed (M13 5874810: automatic Plan/Spec CAR target-cited seeding + `focus_paths`).

### 2026-12-10 · DOGMud · Plan review · private stack-identity implementation plan
- Call: mode auto (became car, target kind "spec" for a plan), rules = the spec + 11 source files,
  5 charters, standard tier, timeout 15m; 10m 17s.
- Findings: 9 findings, 2 concerns, 1 observation; took all 12 in some form, dropped none.
- Good: A-001 (`i.GetSpec().IsStackable()` on a value with a pointer receiver; does not compile)
  and A-007 (stale imports) are the compile checks a plan reviewer should do, both right.
  A-003 was the best: my field-by-field test read its expected answer from the production ignore
  set, so it was tautological again, the same failure the spec review caught one level up. A-010
  (the quest-gear guard counts `RemoveItem` calls per function, so a raw slice delete would slip
  past it) was right and led to a better design (a named `RemoveItemAt` the guard also counts).
  A-009 (quest gear fades off the holder, so "drop a quest copy" is impossible) right.
- Partly wrong: A-009's suggested replacement ("a part-used copy next to a full copy") assumed
  multi-use potions; every potion and ration here is single use. Only ammo works. A-008's fix
  (restore the potion brew) does not fit either: maker names stamp only at craft skill 30, so no
  new character reaches the storage case. Both were content facts it had no files for.
- Missed: nothing found yet.
- Friction: it labelled a plan as target kind `spec`. The 500-file cap again, but this time every
  cited file was passed as a rule and all but two findings were `verified_source`: the lesson
  from the morning held.
- Suggested change: when a finding proposes a player-facing check, flag "content facts unverified"
  if no content files were staged.
- Idle time (owner caught it): I called `skeptics_start_review`, said "I'll fold in what holds",
  and ended my turn. Nothing woke me when the job finished, so the report sat unread until the
  owner asked "still running the review?". Caller error first: an async review needs a blocking
  `skeptics_get_review` (long `wait_seconds`) or a monitor in the same turn. Tool side: nothing
  in `start_review`'s result says "the caller is NOT notified; block on get_review now".
  Suggested changes: (1) the `start_review` reply tells the caller in plain words to call
  `get_review` with a long wait next, and how long the run is estimated to take; (2) allow
  `wait_seconds` up to the run's timeout, so one call can block until done; (3) if the MCP client
  supports it, send a completion notification. Each run would also benefit from finished-at
  times in the report header (it has the duration but not the end time), so a caller can see how
  long a result sat.
**Resolution:** Fixed (M13 5874810: Plan CAR target-cited seeding; M14: explicit blocking guidance in `skeptics_start_review` + UTC `Completed At` metadata); Declined (v5 ruling: keep `wait_seconds` capped at `120` and no MCP server-initiated completion notifications).

### 2026-12-10 · DOGMud · CAR on a branch diff · private stack-identity build
- Call: mode car, diff `1f61950ec..HEAD`, rules = plan, spec + 4 source files, 6 charters, large
  tier, timeout 15m; 7m 31s. This time I blocked on get_review (3 polls at 90 s) and ran the
  boot check meanwhile: no idle gap.
- Findings: 4 findings, 3 concerns; took 4, asked the owner about 2, dropped 1.
- Good: A-001 was outside the diff and real: a regular auction won by an online player whose
  pack refuses the item is neither delivered nor mailed, and the seller is still paid
  (`auctions.go:574`, unchanged since the #375 acquire seam). Exactly the "path that can lose
  one" the task asked for. A-003 (undo test only covers the tail slot, where insert and append
  agree) is a precise "test that cannot fail" catch. A-002 (floor passes a nil spoiled check,
  against the spec's own words) right. A-007 (the craft storage pull is maker-blind, so with
  makers now kept apart it can pull a stranger's component and guarantee a refusal) right on
  reading `planAgainstStorage`.
- Dropped after checking: A-006 (shared Spec pointer mutated by Rename/Redescribe): the only
  production callers are the admin rename and redescribe commands; it predates the diff.
- Friction: the report again lands in `skeptics-reviews/` at the worktree root. The 500-file cap
  cut `internal/crafting`, which turned A-007 into "target text only" although it was right.
- Suggested change: stage the files the diff's changed functions call (one hop) before
  surrounding repo files; `PlanStoragePull` is called from a changed file.
**Resolution:** Fixed (M14: optional `report_dir` override; M13 5874810: `focus_paths`); Declined (v5 ruling: no one-hop AST call-graph staging per M13 §5).


---

# v7 Archived Entries (M17 & M18 — Dec 9–15, 2026)

Archived entries from `docs/field-feedback.md` triaged into v7 (Epic `#23`: M17 `#24` and M18 `#25`).

### 2026-12-14 · DOGMud · BAR rounds 2 and 3 · spec (follow unification, after round 1 above)
- Build: 0.1.0-dev @ 54f7759
- Call: same setup as round 1 (bar, spec, 6 charters, 15m); round 2 8m 37s, round 3 6m 47s.
- Findings: round 2 15 + 7 concerns (12 accepted, 2 in part, 1 owner question, concerns checked against source); round 3 11 + 2 concerns + 1 observation (all accepted, A-009 in part).
- Good: round 3 A-002/A-004 found that the step-mark design (added to answer round 1) broke at a round tick inside a one-second deferred move; the author confirmed it in world.go:928-945 and replaced the design. Round 2 A-005 surfaced a real owner question (flee with Followers off). The task line "owner rulings are binding; do not re-argue" worked: no finding re-argued a ruling, and round 3's A-014 adjudication itself rejected a recommendation that broke answer 8.
- Pushback: round 2 A-008 asked for a repo-wide RemoveMob/AddMob grep guard; 14 non-test files call both today (summons, caravans, ferries), so it cannot be a grep; narrowed to charmed/companion loops. Round 3 A-009's adjacent `go <roomId>` test was wrong: that move is an ordinary walk (mobcommands/go.go:70-80), so followers do follow it.
- Missed: round 2 missed the real trigger of its own n;n concern (Go's exit-message one-second re-run, usercommands/go.go:252-262) and the real risk in A-019 (schedules clearing a charmed mob's path); both found by the author's source checks.
- Tool friction: each round reviews a spec that grew (463, 650, 800 lines); a "changes since the last round" mode that weights new text would cut repeat findings. Polling 5-6 calls per round.
- Suggested change: accept a prior report as input so stage 4 can mark findings as new vs carried over, and say per round whether severity is trending down.
**Resolution:** Declined (v7 ruling #3: no prior-report diff / "changes since last round" mode; heavy state/UX complexity, and binding-rulings lines in `task` already prevented re-arguing in rounds 2–3).

### 2026-12-14 · DOGMud · BAR · spec (follow unification: one follow engine + a Followers setting)
- Build: 0.1.0-dev @ 54f7759
- Call: skeptics_start_review + get_review, mode bar, kind spec, provider claude, 6 charters (intent-requirements, ruleset-compliance, architecture-anti-sprawl, hostile-generalist, test-integrity, state-data-integrity), standard tier, timeout 15m; 8m 23s.
- Findings: 16 findings + 7 concerns; 17 accepted, 3 accepted in part, 7 became owner questions, 0 pure noise.
- Tool friction: `rules` refused a file in the session scratchpad (outside --root) with a trust_boundary error; I dropped it since the spec quotes the rulings. Polling took 6 calls.
- Suggested change: let `rules` accept a file outside --root when it is only read as context (or say in the error which roots are allowed), and for BAR mark findings whose claim depends on code the reviewers could not see as "needs source check" rather than verified_source.
**Resolution:** Fixed in part (M18: `ErrTrustBoundary` now lists up to 5 deterministically sorted, `%q`-quoted allowed `--root` directories with an actionable hint); Declined (v7 ruling #1: do not allow `rules` outside `--root`, preserving `--root` containment).

### 2026-12-14 · CritBench · CAR · diff (#672 slice 4, `ed03ff26..f65ebee5`, worktree repo)
- Build: 0.1.0-dev @ 54f7759
- Call: `skeptics_start_review`, mode car, provider claude, rules = plan + spec + `docs/rulings.md`, 10 focus paths, 6 charters, large tier; 9m 12s. Staging hit the 16 MiB cap at `spells/level_1.rs`, and `candidates/lower.rs` (a central file of the diff) was not staged.
- Findings: 10 total (4 findings, 5 concerns, 1 observation) / 9 acted on / 0 pushed back / 1 left to the owner.
- Tool friction: staging truncation dropped exactly the file most findings pointed into (`lower.rs`), so A-010 was graded `target_text_only` from the patch.
- Suggested change: when a diff is the target, stage the diff's own changed source files before any surrounding repo file, so the cap cuts context, not the target. Give CAR read access to `git log <diff range>` bodies when the task names them as the decision record. When a concern's verification hint is a single assertion, say "cheap to run" so the author runs it before triage.
**Resolution:** Fixed (M18: Tier 1a `diffFiles` now stages strictly before `focus_paths` and surrounding repo files, with ONE bounded dropped-priority warning); Declined (v7 ruling #2: no CAR read access to `git log <diff range>`; pass decisions via `rules` or `task`).

### 2026-12-12 · DOGMud · BAR · plan (touch 3b-1b: More > Recover and Companions)
- Build: 0.1.0-dev @ 54f7759
- Call: `skeptics_start_review` + `skeptics_get_review` (`wait_seconds: 90`, 5 polls), `mode: bar`, target = the plan, rules = the spec, `timeout: 15m`; 5 charters (no product-ux this time), scope tier standard; 7m 30s.
- Findings: 16 total (9 findings, 7 concerns).
- Tool friction: product-ux-design was not auto-selected for a plan that adds player-visible labels ("Assist: on", twins "#2"); it ran on the 3b-1a plan.
- Suggested change: auto-select product-ux-design when a plan or spec proposes player-visible labels or copy (quoted UI strings, "label", "aria"), not only on UX keywords.
**Resolution:** Fixed (M18: added `aria`, `aria-label`, `button`, `buttons`, `menu`, `menus`, `ui label`, `ui labels` to `product-ux-design.yaml` with negative non-UI collision tests).

### 2026-12-12 · DOGMud · CAR · diff (touch 3b-1a as built, PR #1039, `5e7e7a737..HEAD`)
- Build: 0.1.0-dev @ 54f7759
- Call: `skeptics_start_review` + `skeptics_get_review`, `mode: car`, repo = linked worktree, `diff`, rules = plan + spec, 6 charters; 6m 42s.
- Findings: 12 total (3 findings, 5 concerns, 4 observations) / 10 acted on / 0 refuted / 2 deferred / 0 noise.
- Tool friction: the 500-file staging cap hit on a 15-file diff because surrounding-repo staging filled it with help templates before reaching the test helpers the diff calls (`voidScene`, `hoodFixture`, the golden file).
- Suggested change: in CAR staging, rank same-package files of every changed file (including `_test.go` and `testdata/`) above repo-wide non-code assets, so helpers the diff calls are staged before templates.
**Resolution:** Fixed (M18: Tier 4a `touchedDirCodeSiblings` with positive code/test predicate + nested `<dir>/testdata/...` now stages strictly ahead of Tier 4b `_datafiles` non-code assets, protected by role-based dedup and the 60/40 Tier 1c reserve).

### 2026-12-12 · DOGMud · BAR · plan (touch 3b-1a: More button, Hint shortcut, Look around)
- Build: 0.1.0-dev @ 54f7759
- Call: `skeptics_start_review` + `skeptics_get_review`, `mode: bar`, target = the plan, rules = the approved spec, 6 charters; 7m 44s.
- Findings: 20 total (13 findings, 5 concerns, 2 observations) / 17 acted on / 1 refuted / 2 checked and kept as designed / 0 noise.
- Tool friction: none new.
- Suggested change: when a finding's fix is "split the predicate", name the existing symbol when the plan's facts table lists one.
**Resolution:** Noted (clean BAR run; existing Stage 2/4 prompts already instruct citing existing symbols from staged text/rules).

### 2026-12-11 · Novel (*What the Moons Keep*) · BAR (`kind: copy`) · full 39.8k-word manuscript + `STORY_BIBLE.md`
- Build: 0.1.0-dev @ 54f7759
- Call: `skeptics_start_review` + `skeptics_get_review`, `mode: bar`, `kind: copy`, `max_reviewers: 7`, provider `claude`, 5 charters; wall time 11m 48s.
- Findings: 49 total (33 findings, 10 concerns, 6 observations, 0 dismissed) / 36+ acted on / 1 recommendation modified / 0 noise.
- Tool friction / report shape: On a 49-item large-manuscript report, the Markdown output jumps straight from Run Metadata into a 49-row Triage Summary table.
- Suggested change: Add a short "Reviewer Headlines" (or "Panel Snapshot") section near the top of the aggregated Markdown report.
**Resolution:** Fixed (M18: added sanitized `## Panel Snapshot` section right after `## Run Metadata` / `### Warnings` and before `## Unanswered Task Questions` / `## Triage Summary`, powered by existing `CharterCoverage` with zero extra LLM calls).

### 2026-12-09 · CritBench · BAR · plan (1c data slice: port of a collaborator's 7 generators and tables)
- Call: skeptics_start_review, mode bar (old pre-M10 version), 7 charters; 7m 54s.
- Findings: 18 total (7 findings, 9 concerns, 2 observations) / 9 applied / 5 moot / 3 refuted / 1 folded.
- Suggested change: require owner-escalation findings to state user-visible effect; merge findings differing only in framing on the same artifact.
**Resolution:** Pre-v3 baseline (worktree CAR fixed in M10; Stage 4 merge hygiene & deduplication tightened in M11–M13).

### 2026-12-09 · DOGMud · Plan CAR on a plan · touch 3b-0a (item buttons, one stacking rule, storage)
- Call: mode auto (became car), plan target, rules = spec + CLAUDE.md + 6 source files; 6 charters; 11m 08s. Staging still hit the 500-file cap on `world/default/items`.
- Findings: 11 findings, 4 concerns, 4 observations; applied 18 in some form.
- Suggested change: snapshot the targets at start and say so in the report header (hash), so mid-run edits are visible.
**Resolution:** Staging priority fixed (M13 target-cited seeding + M18 Tier 4a code/test priority ahead of `world/default/items` non-code assets); mid-run target-hash header deferred as low priority.

### 2026-12-15 · CritBench · Plan CAR on a plan · #672 slice 5 (the card before the card), revision 1
- Call: mode auto (became car), repo = worktree, target = plan, rules = spec + gates skill; 6 charters; 9m 23s. Relative target paths were rejected (`path ... does not exist`) even with `repo` set; absolute paths worked.
- Findings: 7 findings, 10 concerns, 2 observations; accepted 17, declined 1.
- Suggested change: when the task names a facts table, assign one reviewer to audit it row by row; and accept repo-relative target paths when `repo` is given.
**Resolution:** Fixed (M18: unified mode-free `ResolveRepoRelativePath` resolves relative `targets` and `rules` against `repo` first in both CLI and MCP, including no-`--root` report auto-save); Declined (v7 ruling #4: no task-prose-driven facts-table reviewer routing).

### 2026-12-15 · CritBench · Plan CAR on a plan · #672 slice 5, revision 2
- Call: same as revision 1, plus `focus_paths` (8 paths); 10m 20s. Staging still capped at 16 MiB, so `lower.rs` and `reference_builds.rs` were not staged although `content/candidates` was a focus path.
- Findings: 11 findings, 4 concerns, 2 observations.
- Suggested change: stage `focus_paths` before anything else and report any focus file dropped.
**Resolution:** Fixed (M18: strict deduplicated Tier 1a `diffFiles` > Tier 1b `focusExactFiles` > Tier 1c `focusDirFiles` ordering + ONE bounded `Manifest.Warnings` entry listing dropped priority counts and paths on both file-count and byte caps).

---

## v8 Archived Entries (M19 #27 & M20 #28 — Dec 16–21)

Archived 44 post-v7 entries from `docs/field-feedback.md` resolved across v8 (Epic `#26`: M19 `#27` CAR cited-file staging priority, `exclude_globs`, and Stage 2/4 `task_question_checks`; M20 `#28` `agy` timeout scaling, Stage 4 prompt ordering + 256 KiB cap + safe degraded fallback, and 24 KiB lean MCP inline reports).

### 2026-12-21 · Floodv2 · BAR · M16 Tactical Actions & Autonomous Scouts (spec)
- Build: 0.1.0-dev @ eaca9d9
- Call: `skeptics review --mode bar --kind spec --provider agy --target docs/specs/m16-tactical-actions-scouts.md`; 6 charters (standard scope, 5m per-call timeout); wall time 27m 45s (failed in Stage 4)
- Findings: N/A (Stage 4 repair retry timed out; partial Stage 4 excerpt still surfaced 1 valid FoW gap on `TerritorySnapshot.FortificationBP`)
- Tool friction:
  1. On `provider: agy`, individual reviewer calls routinely take 3.0–4.5 minutes; `hostile-generalist` timed out twice at the 5m default (10m total) and was dropped.
  2. After 5/6 charters completed Stage 2 + Stage 3 (~18m), Stage 4 (`adjudicator`) hit a semantic validation error (`candidate finding(s) silently dropped: S3-001`) at 289s and then timed out on the repair retry at 589s total — discarding the entire 27m run with exit code 1.
  3. Owner noted this same `agy` timeout pattern happened in another session as well; dropping to `max_reviewers: 3` / `--lite` + higher timeout is required as a workaround for now.
- Suggested change:
  1. Give `agy` a higher default per-call timeout (or scale Stage 4 timeout higher than Stage 2, especially when adjudicating 5–6 charters + Stage 3 challenges) and/or default `agy` to a faster model / `lite_model` for reviewer stages.
  2. When Stage 4 repair retry times out after producing a valid-JSON initial draft (only missing one dropped candidate ID), consider either returning a partial/degraded report or giving Stage 4 repair its own fresh timeout budget instead of losing 20+ minutes of completed Stage 2/3 work.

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
