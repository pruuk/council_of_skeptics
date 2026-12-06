# PRD: Council of Skeptics

## 1. Problem & User Outcome
Single-agent reviews suffer from blind spots, sycophancy, and anchoring bias—especially when the same model or conversation that wrote a spec or code also reviews it. **Council of Skeptics** gives a developer (and eventually their coding agents) a repeatable, multi-perspective adversarial review panel that:
- Assigns orthogonal specialists with distinct reasons to distrust the work.
- Enforces strict evidence boundaries (**BAR** vs. **CAR**) so reviewers see only what they should.
- Forces reviewers to challenge each other's claims and adjudicates disagreements without defaulting to majority vote.
- Outputs a deduplicated, evidence-backed Markdown report separated into **Findings**, **Concerns**, and **Observations**.
- Runs on existing AI subscriptions (`claude`, `gemini`, etc.) and local models (`ollama`) instead of paid API billing.

---

## 2. Primary Users & Interfaces
- **MVP (M1–M5):** Local Go CLI (`skeptics review ...`) invoked against a spec/plan/design doc, git diff, commit range, or repo path, producing a structured Markdown report (plus optional JSON metadata).
- **Target Integration (M6):** MCP server invoked directly by coding agents during workflows like `/adversarial-review` and `/implement`.

---

## 3. Review Modes & Evidence Isolation (Stage 1)
Every review runs in one of two explicit modes (auto-selected by the Estimator or explicitly overridden via CLI/MCP flags), enforced by staging permitted inputs into an isolated, read-only per-reviewer workspace:

| Mode | Typical Targets | Staged Evidence | Explicit Exclusions |
| :--- | :--- | :--- | :--- |
| **BAR** (Blind Adversarial Review) | Specs, plans, PRDs, ADRs, design docs, isolated files | Target artifact(s) + authoritative project rules/standards | No repo tree, no git history, no implementation summaries, no prior conversation |
| **CAR** (Contextual Adversarial Review) | Code diffs, PRs, feature branches, subsystem changes | Original task/acceptance criteria, project rules, change diff, surrounding code, relevant `context.md` / architecture docs (read-only repo view) | No write access to host repo; no unrequested host filesystem access |

---

## 4. The 5-Stage Skeptics' Room Protocol

1. **Stage 1 — Establish the Evidence**
   - Validate inputs, run the **Estimator** (unless overridden) to score scope/risk and select mode (`BAR`/`CAR`) + reviewer charters.
   - Freeze and stage the read-only evidence pack per reviewer.
2. **Stage 2 — Independent Investigation**
   - Dispatch selected reviewers in parallel with **zero visibility** into each other's findings (prevents anchoring and groupthink).
   - Each reviewer investigates strictly within its charter and emits structured candidate findings (or an explicit `"no findings"` result).
3. **Stage 3 — Challenge Round**
   - Share anonymized Stage 2 findings across participating reviewers.
   - Reviewers must: challenge weak or unsupported claims, cite supporting or contradictory evidence, identify interactions between separate findings, look for shared root causes, and—for the **Hostile Generalist**—avoid duplicating specialist findings unless adding material evidence or a different root cause.
4. **Stage 4 — Adjudication & Coverage Audit**
   - A separate **Adjudicator** evaluates all findings, challenge arguments, evidence, severity, and disagreements **without automatically trusting majority opinion**.
   - **Coverage / Blind-Spot Audit:** In the same single pass (no unbounded auto-retry loops), the Adjudicator evaluates review quality: did specialists cover their territories, were findings dismissed without evidence, and are there suspicious areas of the diff/doc nobody examined? If major blind spots remain, the Adjudicator recommends targeted follow-up specialists for an optional second run.
5. **Stage 5 — Final Review Report**
   - Emit a deduplicated, severity-prioritized Markdown report with three distinct output tiers plus the Adjudicator's Coverage & Blind-Spot Audit.

---

## 5. Evidence Standard, Anti-Noise Rules & Verdict Tiers

### Structured Finding Schema
Every candidate finding must conform to this schema (validated by the orchestrator; malformed outputs are repaired or flagged, never silently dropped):

| Field | Requirement |
| :--- | :--- |
| `Finding` | Concise statement of the defect or risk |
| `Location` | Exact `file:line` (code) or `doc §section` (spec/plan) |
| `Severity` | `critical`, `high`, `medium`, `low` |
| `Category` | Domain/charter category (e.g., `security`, `state`, `requirements`) |
| `Evidence` | Direct quote, code snippet, or concrete behavior supporting the claim |
| `Failure Scenario` | Plausible step-by-step sequence demonstrating how it fails |
| `Impact` | Concrete consequence if unaddressed |
| `Recommendation` | Specific corrective action |
| `Confidence` | `high`, `medium`, `low` |

### Anti-Noise Rules (Enforced in All Charters)
- **"No findings" is explicitly valid and encouraged** when no real defects exist.
- No hypothetical issues without a plausible failure scenario.
- No stylistic preferences disguised as defects.
- No accepting author summaries or legacy code as proof of correctness.
- No severity inflation.

### Three-Tier Report Output
1. **Findings (Actionable):** Confirmed, evidence-backed defects that warrant fixing.
2. **Concerns (Investigate):** Plausible risks, architectural tensions, or ambiguous areas needing verification.
3. **Observations (Informational):** Non-blocking improvements and design alternatives.

---

## 6. Built-In Skeptic Roster & Extensible Charters
Charters are loaded as **declarative data files** (built-in defaults + optional repo-local overrides/additions in `.skeptics/charters/` so projects can add domain-specific skeptics like `determinism`, `data-migration`, or `supply-chain` without modifying the binary).

Each charter defines: **mission**, **explicit exclusions**, **supported targets** (`code`, `spec`, `both`), **key question**, **activation signals**, and **investigation checklist**.

### Built-In Roster (12 Orthogonal Charters)

| # | Charter | Group | Targets | Key Question |
| :- | :--- | :--- | :--- | :--- |
| 1 | **Intent & Requirements** | Core | `both` | Did we actually design/build what was requested, completely and without scope drift? |
| 2 | **Ruleset Compliance** | Core | `both` | Does this genuinely comply with documented project rules, specs, and ownership boundaries? |
| 3 | **Architecture & Anti-Sprawl** | Core | `both` | Is this the right design for the codebase, or does it add unnecessary coupling, duplication, or complexity? |
| 4 | **Hostile Generalist** | Core | `both` | What suspicious assumption, indirect consequence, or gap did everyone else miss? |
| 5 | **Test Integrity** | Core (code) | `code` | What broken implementation could still pass this test suite? |
| 6 | **Security & Abuse** | Specialist | `both` | If I were actively trying to exploit, bypass, or abuse this, how would I do it? |
| 7 | **State & Data Integrity** | Specialist | `both` | Can this leave the system or persisted data in a state that should never be possible? |
| 8 | **Concurrency & Distributed Systems** | Specialist | `both` | What breaks when operations happen simultaneously, out of order, twice, or not at all? |
| 9 | **API & Integration Contracts** | Specialist | `both` | Do interacting systems actually agree on schemas, errors, versions, and partial-failure semantics? |
| 10 | **Rules Interactions & Emergent Behavior** | Specialist | `both` | What happens when three or more individually valid rules or mechanics apply simultaneously? |
| 11 | **Performance & Operational Resilience** | Specialist | `both` | What breaks at 100x scale, and when it fails in production, can we diagnose and recover? |
| 12 | **Product, UX & Design** | Specialist | `both` | Does this actually serve the end user cleanly, intuitively, and accessibly without friction or dead ends? |

### Estimator Panel Sizing
Rather than running all 12 charters on every change, the Estimator scales the panel (with a configurable cap and explicit CLI overrides):
- **Small change / focused spec (BAR):** 3–4 reviewers (e.g., Intent & Requirements, Architecture & Anti-Sprawl, Hostile Generalist + 1 domain specialist if triggered).
- **Standard code change (CAR):** 4–6 reviewers (Core code panel + triggered specialists).
- **Major architectural / high-risk change:** Up to configurable cap (default 7–8) across relevant specialists + generalists.

---

## 7. Agent-Agnostic Providers, Profiles & Constraints
- **Stack:** Go.
- **No paid API billing required:** Primary adapters wrap subscription-backed agent CLIs (`claude`, `gemini`, extensible to `codex`/others) and local `ollama`.
- **Named Provider Profiles:** Users configure profiles in config (e.g., `daytime` using Claude/Gemini subscriptions so local GPU/CPU stays free during work hours; `overnight` using local Ollama models; `mixed` assigning specific providers per charter/role).
- **Thoroughness > speed**, bounded by per-stage timeouts, configurable concurrency caps, and retry/backoff for subscription rate limits.
- **Packaging & Isolation:** Orchestrator works both **natively on host** (using OS-level staged read-only temp dirs) and via a **single `docker run` container** (for portable deployment and hardened filesystem boundaries). Subscription-CLI auth pass-through inside Docker is a known risk to validate explicitly in M5 without blocking M1–M4.
- **Non-Goals:** Paid API-key billing as a requirement, web UI/dashboard, GitHub PR bot comments (post-M6), auto-mutating target code.

---

## 8. Phased Milestones (Epic → Child Slices)

1. **M1 — Foundation, Evidence Staging & Provider Abstraction**
   - Go project layout, CLI skeleton, config & provider-profile loader (`daytime`/`overnight`/`mixed`), Stage 1 Evidence Packager enforcing **BAR** and **CAR** read-only staged workspaces, pluggable provider interface + `claude` CLI adapter, `ollama` adapter, and a deterministic mock adapter for fast CI tests.
2. **M2 — Core 5-Stage Pipeline, Schema Validation & Markdown Report**
   - Declarative charter loader + starter charters, Stages 2–5 orchestration (parallel Independent Investigation, Challenge Round, Adjudication + Coverage/Blind-Spot Audit, deduplicated 3-tier Markdown report), strict 9-field finding schema validator + anti-noise enforcement.
3. **M3 — Estimator, Dynamic Routing & Full 12-Charter Catalog**
   - Upfront Estimator scoring target type (`spec` vs. `code`), scope, and risk signals to pick mode + panel size + applicable charters; full 12 built-in charters; CLI overrides for mode/reviewers/access; repo-local custom charter loading (`.skeptics/charters/`).
4. **M4 — Multi-CLI Expansion & Reliability Controls**
   - Add `gemini` CLI adapter (and generic CLI adapter pattern for `codex`/others), per-role/charter provider mapping, concurrency limits, timeouts, subscription rate-limit retry/backoff, and malformed-output repair/handling.
5. **M5 — Single-Container Docker Packaging & Isolation Verification**
   - Single `docker run` image, read-only target mounts, documented host auth pass-through for subscription CLIs, and automated isolation tests verifying BAR reviewers cannot read outside their staged directory.
6. **M6 — MCP Server Mode**
   - Expose BAR and CAR reviews as MCP tools so coding agents can invoke Council of Skeptics directly during `/adversarial-review` and `/implement`.
