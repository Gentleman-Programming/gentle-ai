# Native Compact Review Orchestration

**When a final capture returns `status_continuation`, execute its operation and ordered argument tokens unchanged. Do not reconstruct lifecycle selectors from retained prose or transcript state.**

The parent orchestrator coordinates one native transaction; reviewers, refuters, correction actors, and validators receive only their provider-issued role input. Prompt prose never creates authority or decides delivery.

## Entry rule

Review is an extra outside view for high-risk work, never a per-candidate ritual. After an authorized source-mutating implementation is complete and normalized and before reporting it complete, whenever the user-owned review switch is enabled (`gentle-ai review mode status` reads it without changing it), run `gentle-ai review assess --cwd <repo> --agent {{GENTLE_AI_RUNTIME_AGENT_ID}} --json` over it. If you judge this candidate high risk (a rubric item 1-6 applies) even though the diff looks smaller, add `--escalate-item <1-6> --escalate-reason "<one line>"` to that same assess so `review_due` reflects it. Enter this lifecycle only when `review_due` is true (`high_risk`) or the user explicitly asks for a review of this candidate; otherwise do not start one, because the risk tier already routed it. A verifier never replaces this review for a high or escalated candidate: it runs in addition. When you enter, run the STATUS in step 1 and route only from its returned `next_transition`; START begins the review without asking, because the enabled switch already decided it. Skip it when the user explicitly left this candidate unreviewed or while a transaction is already bound to it. A runtime that runs this preflight itself hands the agent the exact returned START tokens and never runs START.

## Lens selection

Review is an outside view of the change from up to four independent lenses. Pick every lens pertinent to what you touched and how you touched it, and only those; a change that touches one concern pays for one lens. Judge by consequence, not by file names or counts:

- `risk` when a mistake could expose, lose, or irreversibly change something: stored data, credentials, permissions, guards, or contracts others consume.
- `resilience` when it changes behavior under failure: errors, retries, timeouts, partial writes, load, or concurrency.
- `readability` when it changes what others read or depend on: public APIs, command output and messages, documentation, or code structure.
- `reliability` when it changes logic or observable behavior that tests should pin.

Give one `--lenses-reason` naming what you touched and how. Requirement compliance is verify's job before review; never choose lenses to re-check specs.

## Atomic lifecycle

1. **Preflight.** Use the returned `next_transition.command` for STATUS when present. Keep its selectors and append only your lens selection. If you escalated, the command already includes the item and reason; never repeat the pair on STATUS or START.

   For an explicitly requested workspace review without a due transition, use selectorless STATUS. Selectorless STATUS evaluates only the current worktree candidate and normally returns one exact START invocation. It never discovers ambient authority from another lineage or worktree: `gentle-ai review status --cwd <repo> --contract gentle-ai.review-integration/v2 --agent {{GENTLE_AI_RUNTIME_AGENT_ID}} --next-transition --lenses <r,...> --lenses-reason "<what you touched and how>"`. Choose the lenses yourself; see "Lens selection" above. Omit both flags only when `gentle-ai review capabilities --contract gentle-ai.review-integration/v2` does not list `start_lens_selection`.

2. **Freeze once.** Invoke only the returned START operation and its ordered tokens unchanged. START freezes one compact atomic transaction with an explicit lineage, worktree, and target binding. It ignores every other lineage and worktree. Capture the returned lineage, revision, and target tokens. An exact replay of an active START may return `replayed`; a genuinely new START is independent.

3. **Stay bound.** A reviewing START carries `next_transition.execute(review.status)` — the provider-issued re-entry for its frozen binding: run it verbatim with the repository as process cwd. Use only the returned tokens for later STATUS and collection, except the post-recovery preflight. After successful `review recover` into `reviewing` under the derived successor name, run the same selectorless v2 preflight from the same worktree: `gentle-ai review status --contract gentle-ai.review-integration/v2 --agent {{GENTLE_AI_RUNTIME_AGENT_ID}} --next-transition`, retaining target selectors but omitting START lens flags. It binds the successor in that slot; follow only its returned `next_transition`. Always route from `next_transition`; the root `action` field is informational. Never infer a command from prose, ambient state, a gate, or a stale reply. Do not start another lineage (except after a rejected correction or to execute the provider-offered `unknown_causality` successor described below), reuse an acknowledged-and-burned lineage, or perform ambient recovery. For `execute`, run the exact operation and ordered arguments. For `collect`, satisfy only the named inputs and their exact capture operations, then ask STATUS again with the same binding. For `stop`, run no lifecycle operation.

4. **Acknowledge exactly.** Native Go owns frozen lenses, provider context and admission, refutation, one bounded correction, repository evidence, targeted validation, and approved closure. A final approved capture commits one pending acknowledgement token and returns `review.acknowledge-approved`; restarted STATUS returns the same operation, ordered arguments, token, and live revision. Only that exact invocation burns authority and artifacts, and on success it prints one `gentle-ai.review-acknowledged/v1` envelope; report the burn from that envelope, never from a later STATUS. Wrong, stale, or replayed acknowledgement refuses without creating a receipt, tombstone, witness, mirror, sidecar, or delivery authority. Unrelated transactions survive unchanged.

The final reviewer, refuter, or targeted-validator capture owns closure. A malformed, incomplete, or unavailable capture never reaches acknowledgement: issue one retained target-bound read-only STATUS and relaunch only when it reoffers the same bound slot. Never invent a binding or retry from prose.

When v2 returns `forecast`, relay it losslessly in the user's language: preserve every step's order and fields (`step`, `kind`, `reason_code`, `description`) and the horizon. Forecast is informational; route only from `next_transition`.

### Cross-repository lifecycle root

A session in repository A may review an explicitly selected nested target in unrelated repository B only after explicit user authorization. Native Go resolves the requested path to the canonical B worktree root; adapters never parse authorization or roots.

- After B is selected, retain canonical B as the lifecycle working root from selectorless STATUS through START, collection, correction, targeted validation, acknowledgement, and burn. Do not fall back to A.
- Run provider-issued command tokens exactly. Never append, remove, or rebuild provider-issued command tokens. When a command omits `--cwd`, run it with process cwd B.
- Opaque `repository_context` can capture or materialize from any process cwd, but the host still retains B for lifecycle continuity. Go owns repository binding; adapters never parse authorization or roots.
- The same lineage text in A and B is independent. Approval awaits acknowledgement in B; exact acknowledgement burns B only, and A remains untouched.

This lifecycle is rendered for exactly Claude Code, Codex, OpenCode, and Pi. Unsupported runtimes remain unavailable before repository or authority mutation.

## Capture and correction

<!-- reviewer-capture-transport:start -->
For each returned `review.capture-result` input, invoke one OpenCode Task: copy `provider_task.agent` exactly as `subagent_type`, and copy `provider_task.prompt` exactly as `prompt`. Do not parse, reconstruct, fence, or append text to either value. The provider task already contains the exact Go-owned binding and reviewer input; never assemble `GENTLE_AI_REVIEW_BINDING` from `arguments` or `artifact_subject`. The Task result must remain the reviewer's raw JSON object, and the live transport hook submits that output to the bound capture. `inspection.status`/`inspection.reason` are the only admission-completeness signal; free text in evidence is never read for it, so an access failure reported only in evidence while `inspection.status` stays `completed` is a false completion.
<!-- reviewer-capture-transport:end -->

After an empty, malformed, schema-invalid, access/provider-failed, or incomplete capture, query the same exact-lineage STATUS. Relaunch only if its fresh `next_transition` reoffers the same bound slot. Never infer a retry from transcript text. A relayed capture passes its result through `--input <path|->`, one per lens in lens order; BOM-less UTF-8 is required on Windows PowerShell 5.1. Tokens carrying `--agent` capture in process with no `--input`.

Only candidate-caused severe findings block. Pre-existing/base-only findings are follow-ups; unknown causality escalates. Severe deterministic and inferential blockers share one read-only refuter batch on a runtime that can run it; elsewhere a deterministic blocker needs no refuter. A four-lens review is long work: before its first lens, give one forecast covering four reviewer runs, the frozen correction budget, and the at-most-one bounded correction.

A correction is native-scoped. When the final reviewer or refuter capture opens `correction_required`, its `status_continuation` is the only re-entry: run its `review.status` operation and ordered tokens unchanged before acting again. Native Go maps edits only to corroborated frozen findings, owns repository evidence and the targeted validator, and permits at most one bounded correction. A correction the targeted validator rejects closes that lineage `escalated`; the finding is still work, not a stop. With an untried fix, change the candidate, run STATUS with the same target selectors and no `--lineage`, and take its fresh START; never reuse the escalated lineage or resubmit the rejected bytes. With no new hypothesis, or when the user leaves the candidate unreviewed, stop and report the attempts. A validator that cannot inspect the immutable trees produced no verdict: surface one blocked human decision and submit nothing. Do not route it to a refuter or another actor without read-only immutable-tree access. Independent requirements/runtime verification never starts another reviewer, refuter, correction, or validator.

After an `unknown_causality` closure, stop unless you have an untried fix. Apply it at the admitted finding location and repeat the same bound STATUS. Follow the ordinary `review.start` only if offered. Never substitute recovery, retry unchanged bytes, or loop after another escalation.

## Start without asking and immutable inspection

While review is enabled, never ask whether to review a candidate: run the provider-returned START unchanged and the review starts, in child sessions and headless runs too. Model runs and forecasts are information, never a question. When the user leaves this candidate unreviewed, obey and do not start it. That is candidate-scoped and is not the kill switch. For technical maintenance, follow provider-directed `review reclaim` or `review recover` without a confirmation prompt. With RDD enabled, only a stale, untouched review qualifies for `gentle-ai review abandon --technical --cwd <owning-worktree> --lineage <id> --expected-revision <revision>`. Report the audit or refusal. Never convert a refusal into automatic manual abandonment. Manual disposition and irreversible `review store-reset` still require explicit authorization; maintenance never grants approval.

Claude Code, OpenCode, Codex, and Pi use the shared Go provider contract. Go owns frozen evidence, binding, schema, byte bounds, validation, admission, and capture; runtime adapters transport opaque provider output. Claude uses a tool-free fresh reviewer; OpenCode relays one host Task through its live Go transport; Codex uses its provider-bound subprocess; Pi uses its gentle-pi-owned relay. Compiled capability is authoritative before repository, target, authority, collection, or process work.

Reviewers inspect only the provider-bound immutable trees. Never hand candidate bytes through `/tmp`, an external file, a repository scratch file, or `GENTLE_AI_FROZEN_CANDIDATE_CONTEXT`. Use the provider-issued inspection path, never the live worktree, index, `HEAD`, or an unbound revision. Never pass `--binary`, change checkout, or substitute live files.

<!-- authority-first-terminal-procedure:start -->
### Authority-First Terminal Procedure

| Order | Operation | Required result |
| --- | --- | --- |
| 01 | canonical initial STATUS above | exactly one current-worktree START preflight; no authority discovery |
| 02 | exact returned START | one compact lineage/worktree/target binding; retain lineage, revision, and target |
| 03 | exact-lineage STATUS and collect | only returned transaction actions; no ambient resume, reuse, or delivery gate |
| 04 | final admitted capture | native readback, approved authority, and one exact acknowledgement continuation |
| 05 | STATUS restart + exact acknowledgement | replayed operation/token/revision; only exact acknowledgement burns authority |
| 06 | terminal lifecycle stop | ordinary repository policy owns any later delivery decision |

<!-- authority-first-terminal-procedure:end -->

### Continue after a stop reason code

A `stop` ends its transition, never approves delivery. Complete atomic inventory: B stays target root; gates stay unmanaged. `D` means `gentle-ai review mode disable --scope clone --cwd <B>`; B ordinary policy decides delivery. `S` means re-query the exact captured target-root STATUS command with lineage and target.

| Reason codes | Continuation |
| --- | --- |
| `captured_artifacts_unverifiable` | Terminal — maintainer inspects B authority, or `D`. |
| `captured_result_selection_unavailable` | Terminal — maintainer inspects lineage, or `D`. |
| `missing_authority_binding` | Terminal — file a bounded defect with lineage, or `D`. |
| `correction_request_unavailable` | Valid authority cannot build a correction request (invalid frozen budget or non-actionable finding). If eligible, the stop's `continuation` names the manual release command (`gentle-ai review abandon --cwd <B>`); obtain its binding template and explicit maintainer authorization, never invent authorization or abandon automatically. Release neither corrects nor approves the lineage; its forecast remains terminal. Without a continuation, stop and report the defect with the lineage. |
| `corrupted_or_unverifiable_authority`, `manual_intervention_required` | Terminal — maintainer inspects authority/lineage, or `D`. |
| `native_stop_required` | Terminal for this attempt. For a rejected correction or `unknown_causality`, follow the distinct changed-candidate routes above. Otherwise the maintainer inspects authority/lineage, or `D`. |
| `empty_base_diff_bootstrap_required` | Terminal — authorized empty-root bootstrap for a new target, or `D`. |
| `lens_context_budget_exceeded` | Terminal — reduce B scope and start a new transaction, or `D`. |
| `correction_context_budget_exceeded` | Release B authority with `gentle-ai review abandon` (run it with no flags for the binding template); `gentle-ai review invalidate` refuses here. Then review B as smaller candidates, or `D`. |
| `managed_assets_outdated` | Run the `gentle-ai sync` command from the stop's `continuation`, then `S`. |
| `staged_workspace_overlay_recovery_unavailable` | Terminal — pass `--lineage <id>` to recover, or drop `--workspace-overlay` and start fresh; otherwise `D`. |
| `corrected_candidate_unavailable` | Change B correction candidate, then `S`. For committed-only review, commit or amend the bounded correction; unrelated tracked worktree edits are ignored. Do not recapture the accepted forecast or reuse the pre-correction target. |
| `recovery_scope_unchanged` | Change B target identity, then retry the exact returned `gentle-ai review recover`. |
| `unachievable_lens_slot` | A host reported a selected reviewer slot unachievable. If transient, re-run `gentle-ai review capture-unachievable` with the same binding and `--withdraw=true` so B re-offers the slot. If not, reduce B scope and start a new review through the selectorless STATUS in step 1, or `D`. |
| `target_already_acknowledged` | Terminal: this exact target was already acknowledged and its review authority burned. No further review action is required; delivery follows ordinary repository policy. Changed targets remain eligible for review. STATUS keeps returning this stop. Only when deliberately requesting a new independent review, use `gentle-ai review start --cwd <B> --contract gentle-ai.review-integration/v2 --agent {{GENTLE_AI_RUNTIME_AGENT_ID}} --target <target_identity> --projection <projection.projection> --consent relay` with this STATUS's fields, adding `--base-ref <projection.base_tree> --committed-only` for a committed range; do not automatically restart this consumed target. |
| `acknowledged_predecessor_passive_delta` | Terminal: this committed range only adds passive content to an acknowledged candidate. No review is required and no authority was created; non-passive changes are offered again. Only for a deliberate independent review, use `gentle-ai review start --cwd <B> --contract gentle-ai.review-integration/v2 --agent {{GENTLE_AI_RUNTIME_AGENT_ID}} --target <target_identity> --projection <projection.projection> --base-ref <projection.base_tree> --committed-only --consent relay`. |
| `acknowledged_boundary_reaches_head` | The reviewed boundary reaches HEAD: nothing unreviewed remains; any new commit is offered again via `S`. |
| `rdd_disabled` | `--scope clone` only clears a clone-local off; `gentle-ai review mode enable --scope global`, then `S`. |

## Delivery follows ordinary repository policy

Shipped `review validate` and gate commands are compatibility/informational only. They never discover authority or decide delivery: enabled gates return `invalidated/unmanaged`; disabled gates return `disabled/unmanaged`. They never allow, approve, block, commit, push, open a PR, or govern release.

After exact acknowledgement burns terminal `approved` authority, the review lifecycle stops. Commit, push, PR, and release remain separate human decisions under ordinary repository policy. A review outcome is informational and never authorizes delivery, including when the selected repository is B.

Historical compatibility commands may read older artifacts manually, but they are never the ordinary lifecycle and never restore delivery authority.
