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

- **v3/v4 archived entries (`docs/field-feedback-archive.md`):** Ten Dec 8–9 entries were resolved in v3 (M10 `7ae3db1`, M11 `9078890`) and v4 (M12 `#16`) and archived.
- **Declined v3 rulings (intentional design boundaries):**
  1. **BAR conservative `any` provenance guard:** Do not weaken `enforceEvidenceBasisProvenance` (prevents merge-laundering of unverified external claims into `verified_source`); addressed instead via Stage 4 merge-hygiene keeping proven in-spec defects separate from `target_text_only` concerns.
  2. **No file-path parsing from freeform `task` prose:** Parsing arbitrary paths out of `task` is a trust-boundary / secret-smuggling risk; pass plan/spec paths explicitly via `rules`.
  3. **No `test | design | prose` Stage 4 schema enum:** Unneeded schema/repair weight; `Verification Hint` is promoted directly under `Location` instead.
- **Declined v4 rulings (intentional design boundaries):**
  1. **No repo test / mutation execution inside Skeptics:** Executing repo tests violates the tool's read-only, no-code-execution security boundary.
  2. **No reading diff files outside `--root`:** Violates `--root` containment; linked worktrees are supported natively in CAR (M10).
  3. **No language-specific import-graph staging parser:** Deterministic 6-tier diff/source/doc prioritization (M12) solves staging starvation cleanly without per-language parsers.

## Entries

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
