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
