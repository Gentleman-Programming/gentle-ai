# Organic RDD — atomic review architecture

> [!NOTE]
> These docs track `main`, which may include unreleased changes. For the latest release, see the [v4.0.0 docs](https://github.com/Gentleman-Programming/gentle-ai/tree/v4.0.0/docs).

← [Back to README](../../README.md)

Receipt-Driven Development (RDD) reviews a finished candidate without taking ownership of delivery. It is deliberately small: native code freezes one worktree candidate, coordinates bounded review, burns completed authority, and returns control to the human.

> For why this architecture exists at all — and what it cost to arrive at it — read [The story of fixing RDD](the-organic-rdd-story.md) first. This page is the technical half of that story.

## The model

- **Review follows work.** A candidate exists before review begins; the parent asks native STATUS to preflight that current worktree only.
- **Native owns review mechanics.** Go derives risk, frozen trees, lenses, provider bindings, admission, refutation, one bounded correction, repository evidence, and targeted validation.
- **Humans own delivery.** Approval never commits, pushes, opens a PR, or overrides repository policy.

## Atomic transaction lifecycle

**The switch is user-owned, and defaults to ON.** RDD is opt-out: unset state
reports `on` decided by `default`, without persisting a preference. Explicit
global or clone-local OFF wins. Automation never toggles the mode automatically.
Use `gentle-ai review mode disable` to opt out; ordinary repository policy
always governs delivery. Enabling RDD revalidates the current
candidate instead of resuming stale obligations.

```text
selectorless STATUS -> exact START -> bound collection -> approved -> exact acknowledge-approved (burn) -> ordinary repository policy
```

### Preflight and START

The orchestrator enters this lifecycle once per candidate, after an authorized implementation is complete and normalized and before reporting it complete, whenever the switch reads enabled. It never skips the preflight because the user did not explicitly ask for a review; only a trivial passive documentation-only edit, an explicitly unreviewed candidate, or an already-bound transaction excuses the STATUS call.

Selectorless STATUS does not scan or resume ambient authority. It preflights the current worktree candidate and returns one exact START invocation. START creates one compact transaction whose lineage, worktree, and target are explicit and immutable.

The parent retains the lineage, revision, and target returned by START. Every subsequent STATUS, capture, and acknowledgement call uses those exact tokens. An exact active START replay can report `replayed`; a genuinely new START is independent. A burned lineage is never reused.

This prevents a historical authority, a sibling worktree, or a stale lifecycle response from steering the current candidate.

### Cross-repository root continuity

A session rooted in repository A can review an explicitly user-authorized nested target in unrelated repository B. Go resolves the requested path to B's canonical worktree root; adapters remain opaque and never parse authorization or roots. Once B is selected, the host retains B through STATUS, consent, collection, correction, validation, acknowledgement, and burn. Provider-issued tokens remain exact; an invocation without `--cwd` runs with process cwd B.

Opaque `repository_context` can materialize or capture from process cwd A, but remains bound to B. OpenCode hosts receive a sealed `rctx3` handle that names B's canonical root, so their relay opens B directly instead of discovering it from the session directory; every other runtime keeps the `rctx2` digest. Identical lineage text in A and B names independent authority: approval burns B only and leaves A unchanged. Ordinary repository policy owns delivery, and any explicitly authorized delivery action runs in B only.

Only Claude Code, Codex, OpenCode, and Pi receive this lifecycle. Unsupported runtimes fail before repository or authority mutation.

### Review and acknowledgement

Reviewers receive provider-issued immutable context, not live workspace state. Adapters are opaque transport: they do not parse bindings, build prompts, admit findings, or decide workflow state. Only candidate-caused severe findings can block. Native review permits one bounded correction and only a validator that can inspect the frozen trees may return a verdict.

Review closes on its final captured event. On `approved`, the parent uses bound STATUS to obtain or replay the exact provider-issued `acknowledge-approved` continuation and executes it unchanged. Only that continuation burns the approved authority and its artifacts; it reports the authority as `burned`. No terminal receipt, tombstone, witness, mirror, or delivery authority remains. Unrelated transactions remain untouched.

Any non-clean acknowledgement or burn outcome is not a completed review. This includes malformed or empty output, transport failure, post-mutation ambiguity, and the case where terminal authority may already be committed. The parent retains the exact lineage, revision, and target, queries bound STATUS once before any replay, then follows only the returned action. It never falls back to ambient recovery or invents another lineage.

## Informational gates

`review validate` and its named gates are compatibility/informational commands. They do not inspect authority, choose a lineage, allow, approve, or block a delivery.

| RDD mode | Result |
| --- | --- |
| Enabled | `invalidated/unmanaged` |
| Disabled | `disabled/unmanaged` |

Ordinary repository policy remains the delivery mechanism.

## Delivery boundary

Review completion is evidence about the completed transaction, not delivery authority. Commit, push, PR, release, and archive remain governed by ordinary repository policy and their own explicit authorization. When B was selected from A, any authorized delivery action runs in B only.

## Runtime boundary

The atomic lifecycle is rendered only for Claude Code, OpenCode, Codex, and Pi. In a user-global Claude Code or Codex install, the always-loaded core carries the contract title, its preamble, its entry rule, and an instruction to read `gentle-ai/orchestrator/orchestrator-verification.md` under the runtime's config directory before any review lifecycle operation; that module holds the rest of the runtime-bound contract, and if it is missing no review starts until `gentle-ai sync` restores it. User-global OpenCode does the same with a native skill, `gentle-ai-review`, that the agent loads by name. Every other layout keeps the full contract inline. So does a user-global Claude Code install without a module ledger, or an OpenCode one, when something of the user is in the way of the module or skill; Codex has no such fallback. Generic and non-RDD runtime guidance keeps ODD routing and makes no review-transport promise. Pi receives the review execution contract through `orchestration/pi.md` in the provider contract bundle, which gentle-pi mirrors and injects at session start; gentle-ai writes nothing into the Pi system prompt. The same bundle carries Pi's rendered ODD routing block as `routing/pi.md` (contract 1.4.0), so gentle-pi can consume the routing canon from gentle-ai instead of a hand copy once it mirrors a 1.4.0 bundle (a follow-up change in gentle-pi).

## Historical compatibility

Older contracts and historical artifacts may be read through explicit manual compatibility operations. They do not participate in the ordinary atomic lifecycle, restore burned authority, or decide delivery.

## The full lifecycle, end to end

The organic implementation route, with RDD entering at the end over the frozen candidate:

```mermaid
flowchart TD
    A["User requests a change<br/>(Claude Code · OpenCode · Codex...)"] --> B{"Implementation<br/>route"}
    B -->|"understood work,<br/>or no named reason"| C["Direct inline"]
    B -->|"map needed to decide,<br/>parallel units, or context backstop"| D["Delegated direct<br/>(one bounded worker per unit)"]
    C --> E["Implementation + tests"]
    D --> E
    E --> F{"RDD enabled?<br/>(user-owned, opt-out)"}
    F -->|"off (explicit)"| Z["Ordinary delivery<br/>reports disabled/unmanaged"]
    F -->|"on (default or explicitly enabled)"| G["review status --next-transition<br/>(provider-owned negotiated route)"]
    G --> H{"Risk frozen<br/>at START"}
    H -->|"low"| I["Structural readback<br/>0 lenses · silent"]
    H -->|"medium"| J["1 focus lens<br/>+ consent"]
    H -->|"high"| K["Canonical 4R + consent + forecast<br/>Risk · Resilience · Readability · Reliability"]
    J --> L["Reviewers inspect the immutable candidate<br/>(review inspect-candidate)"]
    K --> L
    L --> M{"Severe candidate-caused<br/>findings?"}
    I --> N["Review outcome: approved<br/>(informational)"]
    M -->|"no"| N
    M -->|"yes"| O["One bounded correction<br/>(frozen budget)"]
    O --> P["Fix validator<br/>(read-only, immutable trees)"]
    P -->|"passes"| N
    P -->|"fails with evidence"| Q["Escalated"]
    P -->|"no access to the diff"| R["Inconclusive: attempt not<br/>consumed, capture again"]
    R --> P
    Q --> S["review recover<br/>(authorized successor)"]
    N --> AK["review.acknowledge-approved<br/>exact one-time token · only this<br/>burns/closes the lineage"]
    AK --> T["Ordinary repository policy"]
    T --> U["Commit → Push → PR"]
    Z --> U

    style N fill:#2D4F67,color:#fff
    style AK fill:#2D4F67,color:#fff
    style Q fill:#B8860B,color:#fff
    style U fill:#2D4F67,color:#fff
```

Native review transitions own repository identity, candidate scope, lifecycle transitions and safe continuations. When scope changes or an operation is interrupted, use provider-owned status and recovery -- never infer authority from agent narration. Compact receipts, `FINALIZE` and delivery gates are retired; `review validate` and gate compatibility surfaces are unmanaged and never govern delivery.
