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
