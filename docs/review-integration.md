# Review Integration Contract

> [!NOTE]
> These docs track `main`, which may include unreleased changes. For the latest release, see the [v4.0.0 docs](https://github.com/Gentleman-Programming/gentle-ai/tree/v4.0.0/docs).

← [Back to README](../README.md)

`gentle-ai.review-integration/v2` coordinates one immutable review transaction at a time. Go owns the candidate snapshot, review admission, correction boundary, terminal burn, and all provider-facing bindings. Claude Code, OpenCode, Codex, and Pi transport provider-issued work; no runtime adapter decides review or delivery.

## RDD defaults to ON

RDD is on by default and opt-out. With no configured preference, status reports `effective: on, source: default` without saving a user decision. Explicit global or clone-local OFF wins; use `gentle-ai review mode disable` to opt out. A global OFF never depends on reading the clone-local override: `review mode status` reports `off (decided by global)` and the stop hook stays silent even when the Git common directory cannot hold review authority, such as an SMB/UNC share on Windows. With reviews on, that directory is refused with a typed unsupported-filesystem error whose continuation is `gentle-ai review mode disable --scope global` or moving the repository to a local NTFS or ReFS volume. A local long-path form such as `\\?\C:\repo\.git` is refused the same way, but the refusal does not describe it as a remote share. When the mode cannot be resolved, `review mode status`, `enable`, and `disable` print `receipt-driven development: unavailable` instead of a deciding source; the `--json` result keeps the fail-closed `off` projection. Automation must not toggle the mode or persist a preference on the user's behalf. While RDD is on, a review that is due starts without asking and uses models. Delivery always follows ordinary repository policy. Enabling revalidates the current candidate; it never resumes stale authority.

## Quick path

The orchestrator enters this lifecycle once per candidate, after an authorized implementation is complete and normalized and before reporting it complete, whenever the switch reads enabled; it does not wait for the user to ask for a review.

1. Preflight only the current worktree with selectorless negotiated STATUS.
2. Execute its exact START, then retain the returned lineage, revision, and target tokens.
3. Use those exact tokens for every STATUS and capture call; after approval, run only the exact acknowledgement transition STATUS or the terminal response owns.
4. Follow ordinary repository policy for commit, push, PR, release, and archive.

```bash
gentle-ai review status \
  --cwd <repo> \
  --contract gentle-ai.review-integration/v2 \
  --agent claude-code \
  --next-transition
```

Claude Code also gets a deterministic per-session baseline and end-of-turn reminder through its installed `SessionStart` and `Stop` hooks, both backed by the review stop-hook subcommand: SessionStart records the session's starting candidate, and Stop reminds only about candidates that session itself produced; neither starts a review by itself.

These hooks, like the telemetry and skill-registry hooks, are added to Claude Code settings that use comments or trailing commas (JSONC): the hook writers preserve content outside `hooks`, except that global install and sync also insert the missing `env.CLAUDE_CODE_ENABLE_TODO_TOOLS` preference for Momentum. They preserve existing environment values and comments. Other settings writers, such as persona, permissions, and output style, still normalize the file. When the `hooks` value holds comments, or its key is duplicated or spelled with escapes, the hook writers stop with an error and leave the file unchanged rather than normalize it.

## Cross-repository root

A session in repository A may review a nested target in unrelated repository B only after the user explicitly authorizes B. Native Go resolves the requested path to B's canonical worktree root; adapters carry opaque provider output and never parse authorization or roots.

| Rule | Contract |
| --- | --- |
| Lifecycle root | After B is selected, the host keeps canonical B from STATUS through START, collection, correction, targeted validation, and burn. A is never a fallback. |
| Commands | Run provider-issued tokens unchanged. If a command omits `--cwd`, run it with process cwd B. |
| Opaque capture | `repository_context` can materialize or capture from another process cwd, but remains B-bound. |
| Isolation | Equal lineage text in A and B names independent transactions. Approval burns B only; A remains untouched. |
| Delivery | Ordinary repository policy and any explicit delivery authorization name B. Approval never authorizes delivery. |

This lifecycle is available only to Claude Code, Codex, OpenCode, and Pi. Unsupported runtimes fail before repository or authority mutation.

### Repository context handles

The provider-issued `repository_context` stays opaque (#3797). Its format depends on the runtime that STATUS renders for: the declared `--agent`, else Pi when the exact Pi relay handshake (`GENTLE_PI_REVIEW_RELAY_CONTRACT`) is present, else the lineage's frozen runtime. A lineage that froze no runtime keeps the manual route.

| Handle | Issued to | Resolution |
| --- | --- | --- |
| `rctx2_` + sha256 hex | Claude Code, Codex, Pi, manual, and every START/STATUS envelope | A digest over repository identity, lineage, target, and revision, verified against the caller's repository (`--cwd`). |
| `rctx3_` + unpadded base64url | OpenCode collect inputs and provider tasks only (#5136, #4516) | Seals B's canonical root and identity digest with AES-256-GCM under a private per-user key, `~/.gentle-ai/review-context.key` (32 bytes, mode `0600`, created on first use). Go opens the repository at the sealed root only, re-derives the digest, and requires live authority. Host cwd, worktree registries, and submodule lists never take part. |

The OpenCode relay resolves `rctx3` only; given `rctx2`, it refuses and names the OpenCode STATUS that reissues the Task. Other commands dispatch by prefix, so an OpenCode host can run `capture-result`, `capture-unachievable`, or `lens-context` with its collect input from any cwd. The targeted validator's corrected `inspect-candidate` also accepts either prefix. The direct corrected-inspection resolver requires the open correction authority instead of rebuilding the live correction, so it stays bound to the frozen request after later workspace edits. The provider-issued binding entrypoint that `gentle-ai review inspect-candidate` uses still rebuilds the request from the live tree, so it can refuse after workspace drift. A tampered handle, another user's handle, a moved or replaced root, or stale authority refuses without mutation. An unsafe key file refuses with its repair.

### First dispatch on new Pi reviews

The first reviewer task changes the store revision, **not** the collect binding. Go records dispatch before printing a task (`capture-result --materialize` or `lens-context`) or invoking a reviewer, even through another runtime. Each lens keeps its original collect tokens for submission. Preflight and STATUS do not record dispatch.

Submitting a result directly or exporting a bundle also counts: a copy could issue a task independently. With RDD disabled, operations requiring that first write refuse. A failed delivery after the write still counts; dispatch proves neither a result nor approval. Contradictory dispatch fields cannot authorize the first write or automatic abandonment. Older reviews remain untracked. Use the updated provider for tracked reviews; older binaries reject the new field.

### Opaque repository-context refusals

An `rctx2_` handle is an opaque hexadecimal digest, not a path or proof of active authority. Resolution checks the supplied repository and binding against current authority without mutating it.

| Code | Meaning and next action |
| --- | --- |
| `rctx2_binding_unusable` | Structurally invalid handle or binding tuple, or a tuple that does not match the supplied repository and handle. Verify `--cwd` names the intended repository, then obtain the exact native `next_transition`; do not reconstruct tokens. A digest mismatch cannot identify which field differs. |
| `rctx2_resolution_failed` | An underlying repository or authority check failed. Inspect the scrubbed cause and verify the repository and active binding; refreshing alone may not repair missing, unreadable, or mismatched authority. This does not prove the binding was valid when issued. |

Git ownership refusals retain `git_repository_untrusted`; authority from a newer release retains `review_authority_newer_release`. Neither is repaired by refreshing a transition. Unrelated, non-V2 errors retain their existing generic classification.

## Atomic lifecycle

### 1. Selectorless STATUS selects the next step

Selectorless STATUS evaluates only the current candidate in the selected worktree. It normally renders one exact START invocation. A pending acknowledgement or, in v2, a reviewing recovery successor in the exact worktree-and-target START slot takes precedence. STATUS does **not** discover ambient authority, resume another worktree, recover history, or select a stale lineage. After this preflight, the parent runs only the returned `next_transition` and its ordered tokens.

#### START options through STATUS (`start_options_preflight`)

A parent that runs only provider-issued tokens passes the START options to the negotiated STATUS instead of appending them to the START it receives. `review status --contract <contract> --next-transition` accepts `--request-context <file>`, `--escalate-item <1-6>`, `--escalate-reason <text>`, `--lenses <r,...>`, and `--lenses-reason <text>`:

- STATUS validates them with START's own rules (see the two sections below) before it reads the repository, and creates no authority. A refusal is a `not_started` `invalid_request` failure, and nothing is written.
- When the next transition is a fresh `review.start` (`fresh_target_ready`), its arguments end with the options: `request-context` (the absolute path of the file), then `escalate-item` and `escalate-reason`, then `lenses` (canonical lens names in 4R order) and `lenses-reason`. The binding and every other argument are unchanged. START itself reads the file again and freezes the request and the escalation.
- Other transitions refuse these options because they do not run START. The exception is a v2 selectorless STATUS resuming the exact reviewing recovery successor: a `--lenses` and `--lenses-reason` pair that matches the successor's frozen selection and reason is accepted without changing authority. Otherwise, rerun STATUS without the options, follow its transition, and pass them again to the STATUS that offers `review.start`.
- The options require `--contract` and `--next-transition`, and each may appear only once.

Omitting the options leaves the START vector unchanged. Forward the options through STATUS only when `review capabilities` lists `start_options_preflight`; see "Detecting support" below.

### 2. START freezes an independent transaction

START freezes the candidate in one compact transaction, explicitly bound to its lineage, worktree, and target. It selects risk and lenses natively. Capture the returned lineage, revision, and target tokens.

An exact replay of an active START can return `replayed`. A genuinely new START is independent. Do not reuse a burned lineage.

#### Request context (`--request-context <file>`)

Pass `--request-context <file>` to show the lenses what the change intends. Lenses read the request as intent only and still review through their own lens: requirement and specification compliance belongs to verify, which runs before review. The file holds the verbatim request or feature specs. START freezes its exact bytes and their hash with the authority, exactly like `--policy`:

- Every lens context then carries a `GENTLE_AI_REVIEW_REQUEST_CONTEXT` section. The instruction tells the lens to use it only to understand the intended change, including which existing behavior it was asked to change, and not to audit the candidate against it.
- The refuter prompt carries the same section, framed as untrusted evidence, so the refuter can tell behavior the request asked to change from unrequested scope. The section is part of the prompt only: the refuter request JSON and its `request_hash` are unchanged.
- The request counts against the lens context budget and against the refuter prompt START measures. A request that cannot fit beside the evidence in either is refused by START before any authority exists; it is never truncated.
- The request hash is bound into the capture phase revision, so every artifact subject commits to it. Replaying START on the same lineage with a different request is an `atomic_start_conflict`.
- Recovery successors inherit the frozen request. A repeated START repeats `--request-context`.

The file may end with an optional verify section opened by a line `## Verify` (per-spec verdicts and probes). Verify results are inside evidence, so the reviewers never see them: the lens context and the refuter prompt carry the request only up to that heading. The frozen bytes and their hash still include the whole file, and recovery successors inherit it unchanged.

The file must be non-empty UTF-8 text, and the flag may appear only once. Without the flag, START, the lens context, the refuter prompt, and the persisted authority are unchanged. Authority that carries a request context is persisted with two extra fields (`request_context_hash`, `frozen_request_context`).

If the candidate alone fits the lens context budget and the request is what overflows, START's `lens_context_budget_exceeded` refusal names `--request-context` and says to shorten the file or omit the flag. When the candidate also overflows, the refusal asks for smaller candidates and adds that the request counts against the same budget.

Older binaries and the new fields: a binary released before `--request-context` (or before the START escalate flags below) cannot decode authority that carries `request_context_hash`, `frozen_request_context`, or `agent_escalation`. Its `review status` reports that lineage with `applicability: corrupted` and action `repair_authority`, and its `review repair` does not support that repair, so the older binary can neither continue nor repair the lineage. Continue it with a binary that includes these fields. Authority started without them keeps its bytes and stays readable by older binaries.

#### Agent escalation (`--escalate-item <1-6> --escalate-reason <text>`)

START accepts the same escalation pair as `review assess`, with the same validation: both flags or neither, an item from 1 to 6 of the shared high-risk list, and a non-empty reason of at most 500 bytes (UTF-8) on one line. Each flag may appear only once.

- The escalation raises `passive` or `medium` to `high`, so START selects the canonical 4R lenses. It never lowers a tier.
- `risk_reasons` gains an `agent_escalation` reason (signal `agent_escalation`, no path). `risk_evidence` names it as "the agent that made this change flagged it as high risk".
- START freezes the escalation with the authority (`agent_escalation` in the state and in its START binding) and binds it into the capture phase revision. Replaying START on the same lineage with a different escalation, or without it, is an `atomic_start_conflict`.
- Recovery successors inherit the frozen escalation and stay `high`. A repeated START repeats both flags.

Without the flags, START and the persisted authority are unchanged. Authority that carries an escalation is not readable by older binaries; see the request-context compatibility note above. When an escalated `review assess` returns `next_transition`, its STATUS command already includes the item and reason. Add any lens selection to STATUS, not START. Run the fresh START exactly as returned; do not repeat the escalation on either command.

#### Agent lens selection (`--lenses <r,...> --lenses-reason <text>`)

The agent names the 4R lenses pertinent to what it touched and how, instead of taking the tier default (one `review-reliability` lens for `medium`, all four for `high`). `--lenses` takes a comma-separated list of `risk`, `resilience`, `readability`, and `reliability` (or their `review-` names). `--lenses-reason` is a non-empty one-line reason of at most 500 bytes. Both flags or neither, each at most once, never together with `--focus`.

- START runs exactly the named lenses, in canonical 4R order, on a `medium` or `high` candidate. A `high` candidate may run fewer than four. A candidate that selects no lenses (structural readback) refuses a selection.
- START freezes the reason with the authority (`lens_selection_reason` in the state and in its START binding) and binds it into the capture phase revision. Replaying START on an active lineage keeps its frozen selection: a resume that names a different selection or reason replays the existing authority and returns the frozen `selected_lenses`. Any other immutable difference is still an `atomic_start_conflict`.
- Recovery successors inherit the selection and its reason. A repeated START repeats both flags.

Without the flags, START keeps the tier default and the persisted authority is unchanged. Authority that carries a selection is not readable by older binaries; see the request-context compatibility note above.

#### Detecting support (`review capabilities`)

Callers detect both START inputs, and their STATUS preflight, from `gentle-ai review capabilities` instead of probing START or STATUS. Both negotiated advertisements (`capabilities/v1.5` and `capabilities/v2.6`) list four optional features:

Legacy v1 authority is unsupported, so `capabilities/v2.6` does not announce it: `compatibility.modes` is `["compact-v2"]`, there is no `compatibility.legacy_window`, and `legacy_v1_target_scoped_read_only` is not a mandatory feature. The published `capabilities-v2.6.schema.json` was corrected in place for this (no version bump). The frozen `capabilities/v1.5` advertisement still carries the legacy mode and window its published schema requires.

| Feature | Input | Requires |
| --- | --- | --- |
| `start_request_context` | START `--request-context <file>` | `compact_v2_authority` |
| `start_agent_escalation` | START `--escalate-item <1-6> --escalate-reason <text>` | `risk_reasons` |
| `start_options_preflight` | STATUS `--next-transition` with the same three flags | `native_next_transition`, `start_agent_escalation`, `start_request_context` |
| `start_lens_selection` | START and STATUS `--lenses <r,...> --lenses-reason <text>` | `start_options_preflight` |

`start_request_context` and `start_agent_escalation` promise the flags on a direct START only. A binary that lists them without `start_options_preflight` rejects the flags on STATUS. When a feature is absent, omit its flags: released binaries without it reject them. The published v1.5 and v2.6 schemas accept historical optional-feature counts (13 and 15), advertisements with the two START features only (15 and 17), advertisements with the preflight but without `start_lens_selection` (16 and 18), and current counts (17 and 19); the contract version alone does not prove support for any of the four. Older advertisements (`capabilities/v2.3` through `v2.5`) keep their exact feature lists.

### 3. Bound calls drive the transaction

A reviewing START carries `next_transition.execute(review.status)` — the provider-issued re-entry for its frozen binding. Run that command verbatim with the repository as process cwd. Except for the documented [selectorless preflight after recovery](#native-recovery-for-an-explicitly-selected-lineage), use only the exact tokens from returned transitions for later STATUS and bound captures. Route only from the returned `next_transition`:

| Transition | Parent action |
| --- | --- |
| `execute` | Run the exact operation and ordered arguments unchanged. |
| `collect` | Provide only its named input through its exact capture operation, then query bound STATUS again. |
| `stop` | Run no lifecycle operation. Do not infer a recovery from prose. |

A forecast is descriptive, not a route. Relay every forecast step and horizon losslessly, but execute only `next_transition`.

#### Untracked selection in bound STATUS

When no runtime agent is resolved, STATUS v9 offers manual selection without a `submission`. Omitting `--agent` alone does not guarantee this: a bound review can supply its frozen runtime.
With `--agent=pi`, older Pi can decode the historical submission when the
bound-selection opt-in is absent or unrecognized. That submission carries the
target selector but omits `--lineage`; it does not let older Pi recover the
bound review through selection.

For an explicitly selected authority, the exact environment setting
`GENTLE_AI_BOUND_SELECTION_CONTRACT=gentle-ai.review-bound-selection/v1` lets
STATUS with a named runtime emit a submission that preserves `--lineage`.
A compatible Pi refuses to replay an unbound submission for a bound review;
it must not infer a lineage or retry with unbound tokens. For manual selection,
rerun STATUS with the same lineage and target selector, adding `--untracked-scope`,
`--expected-untracked-inventory`, and `--intended-untracked` for each selected path.

#### Unknown causality: one ordinary successor

After an `unknown_causality` closure, verify a fix and repeat the **bound v2 STATUS** with the same selectors. A different candidate tree and identity can offer one ordinary `review.start`, not maintenance. The provider checks for change, not correctness: even formatting or an unrelated edit can spend the single attempt. Only the new review judges the fix. An unchanged candidate or a second successor stops.
The successor name binds the predecessor revision; the original authority remains escalated. Run the returned START unchanged: it checks the live candidate and predecessor revision, then inherits the frozen request without reopening its file. Do not append `--request-context` or change the consent, escalation, or lens selection. Replay the same tokens to resume. Never turn a stop into a selectorless retry. Explicit recovery remains separate.

#### Native recovery for an explicitly selected lineage

When native STATUS selects legal, representable recovery, its returned
`review.recover` invocation carries four core arguments: predecessor lineage,
exact predecessor revision, successor lineage, and disposition. Replay every
returned target selector unchanged, including declared untracked scope and its
inventory digest. Native RECOVER derives actor, reason, and the exact audit
binding; consumers must not manufacture an external authorization collection.
This does not supply missing runtime consent or authorize delivery.

To recover only the target you checked, pass `--expected-target-identity` to
`review recover` with the exact top-level STATUS `target_identity` (`sha256:`
plus 64 lowercase hex digits). A blank or mismatched value stops recovery before
it creates a successor. Rerun STATUS with the same selectors and check the new
target before retrying. Omitting the flag leaves the target unpinned.

STATUS preserves an explicit `--recovery-successor-lineage`; otherwise it derives
one name from the existing worktree-and-target identity. It never searches for
an available suffix. An occupied name, the predecessor's own name, or an already
recorded successor fails closed with a read-only `review inspect-authority`
diagnostic. Run that diagnostic with the requested repository as process cwd;
do not invent a new successor to bypass the conflict.

After successful `review recover` into `reviewing` under the derived successor name,
run the same selectorless v2 STATUS preflight from the same worktree:
`gentle-ai review status --contract gentle-ai.review-integration/v2 --agent {{GENTLE_AI_RUNTIME_AGENT_ID}} --next-transition`,
retaining the target selectors. This documented entry binds the
successor in that slot; follow only its returned `next_transition`. STATUS
still bound to the predecessor cannot offer another recovery.

When strict compact-state decoding and historical compatibility both fail,
`CompactStore.Load` reports the lineage and both failure causes, retaining the
strict error as its wrapped cause. The record remains rejected and unchanged;
`review inspect-authority` keeps its existing problem codes, not these details.
This diagnostic does not grant compatibility, recovery, or mutation authority.

Explicit compatibility remains available through the complete successor,
`--recovery-actor`, `--recovery-reason`, and `--recovery-authorization` binding.
STATUS renders the existing seven-argument RECOVER form only for an exact binding.
Explicit empty/wrong authorization or a partial tuple refuses without mutation;
it never falls back to self-derivation. Core recovery legality remains unchanged,
including failed-criteria and accounting-only evidence checks.

### 4. Approved authority awaits acknowledgement, then burns

Native Go owns frozen lenses, provider context and admission, refutation, one bounded correction, repository evidence, and targeted validation. A successful final capture or zero-lens START first records `approved` with one exact acknowledgement transition. The terminal closure and approved authority remain replayable until that acknowledgement succeeds.

| Moment | Consumer action | Native behavior |
| --- | --- | --- |
| Approval response | Retain the provider-owned acknowledgement operation, ordered arguments, binding, and token exactly as returned. | START or the terminal closure returns `approved` without burning the authority. |
| Retry before acknowledgement | Re-query bound STATUS; do not reconstruct or substitute an acknowledgement. | STATUS reoffers the same exact acknowledgement transition while the approved authority remains current. |
| Wrong, stale, or mismatched acknowledgement | Treat the error as non-mutating, retain the original binding, then re-query bound STATUS. | Validation fails before mutation; the authority and pending acknowledgement remain replayable. |
| Exact acknowledgement | Run the returned command once. If its outcome is uncertain, re-query bound STATUS instead of guessing or replaying an invented command. | Under the existing lock, Go validates the complete binding and token, then burns the exact lineage and artifacts. |

The acknowledgement transition is an execution detail of `gentle-ai.review-integration/v2`; it does not authorize delivery. Escalated and other non-approved terminal paths retain their existing response and STATUS behavior and do not gain an acknowledgement transition. After a malformed, incomplete, or unavailable capture, retain the exact lineage, revision, and target binding, query bound STATUS once, and follow only the reoffered capture route.

After a successful burn, no terminal receipt, tombstone, witness, mirror, or delivery authority survives. Other lineages and worktrees are unaffected.

## Reviewer transport

The provider contract is shared by Claude Code, OpenCode, Codex, and Pi. Go derives frozen trees, manifest, subject hash, role, binding, schema, evidence limits, and admission. Adapters transport opaque provider output and never parse bindings, manufacture a verdict, or mutate review authority. Gentle AI writes nothing into the Pi system prompt because gentle-pi owns it, so this contract ships as `orchestration/pi.md` in the published provider contract bundle, which gentle-pi mirrors and injects at session start.

The in-process Claude Code reviewer uses the saved model and effort for each role (`risk`, `readability`, `reliability`, `resilience`, `refuter`, and `validator`). It passes `--effort` only for a non-default effort supported by the assigned model, using the same compatibility rule as generated `review-*` subagents. Default effort and legacy model-only assignments omit the flag. Missing or malformed assignments preserve native defaults or a valid legacy model fallback. The reviewer keeps `--setting-sources ""`; it does not inherit user or project effort settings.

Each provider-issued capture input is one slot. Its reviewer prompt starts with `GENTLE_AI_REVIEW_BINDING ` followed by one-line binding JSON. The reviewer reports completed inspection of the full manifest and supplies structured findings and evidence. It does not need to copy `subject_hash` into its output. A submitting host passes the provider-issued `--subject-hash` from the collect binding unchanged. Capture refuses an empty, malformed, or different host hash and ignores the echo when the host hash matches. When `capture-result --agent` launches the reviewer itself, the invocation already binds the slot, so a missing or mismatched echo cannot block capture. External `--input` (including stdin) without a host hash uses the provider-derived subject; any echo must match that slot's current or legacy v1 subject. An echo mismatch does not consume the slot: re-run the lens and capture the corrected result on the same lineage. On malformed, incomplete, or unavailable inspection, query bound STATUS again; relaunch only when it reoffers the exact same slot.

Reviewers inspect only provider-bound immutable trees. They never inspect the live worktree, index, `HEAD`, or another revision, and candidate bytes must not move through `/tmp`, a repository scratch file, or `GENTLE_AI_FROZEN_CANDIDATE_CONTEXT`. The one exception is the Codex refuter probe below: Go itself writes the frozen candidate tree into a fresh scratch copy it creates and removes.

In `proof_refs`, an unquoted `path:line` can contain spaces (for example, `see release note (08-09-2026).md:1`). A spaced citation must match a file in the frozen base or candidate tree, including unchanged supporting files; its file name may start with an opening delimiter or contain an apostrophe (`see (draft) notes.md:1`, `see John's notes.md:1`). Other citations in the same string are still checked separately. A citation refused for that ambiguity reports reason `ambiguous_unquoted_repository_path` under `proof_path_out_of_scope`, and its diagnostic says to quote it; `unknown_or_malformed_repository_path` remains the reason for a path the frozen trees do not contain. If slash-bearing prose could be part of the path, quote the entire citation, including the line number (for example, `` For input/output see `release note (08-09-2026).md:1` ``). An ambiguous unquoted citation is rejected without consuming the lens slot.

Dependency locks (`package-lock.json`, `npm-shrinkwrap.json`, `pnpm-lock.yaml`, `yarn.lock`, `go.sum`, and `Cargo.lock`, including nested paths) retain their generated classification in the changed-path manifest and carry complete frozen patches as semantic evidence. Existing changed-line accounting is unchanged: text lockfile additions and deletions are still counted. Lenses, refuters, and targeted validators use the same evidence policy; other generated outputs retain metadata-only summaries. The existing 4 MiB native ceiling and any smaller runtime-context budget still apply: oversized evidence is refused, never truncated, and tool-free reviewers receive no additional tools.

### Non-lens provider roles: refuter and targeted validator

`gentle-ai review capture-refuter` and `gentle-ai review capture-validation` bind the transaction-wide refuter batch and the correction-bound targeted validator the same way `review capture-result` binds a lens — `--lineage`, `--target`, `--expected-revision` (plus `--request-hash` for the validator) — and exactly one of three modes. A compiled runtime (Claude Code, Codex, OpenCode) passes `--agent` and `--execute`: Go materializes the role request, runs its own in-process adapter, and admits the raw result; no submission descriptor exists for this form, and `--materialize`/`--input` refuse typed for it. Pi is host-relay, so `--execute` refuses typed for it: Go never spawns a process for a pi role. STATUS instead renders the pi collect input as `--materialize=true` plus a `submission` descriptor, exactly like the lens `capture-result` path — `gentle-pi` materializes the read-only prompt, runs the model itself, and submits the raw result through `--input=<path|->`, whose `{{value}}` slot repeats every binding token (including `--agent`) and drops only the `--materialize` selector. Go admits that submission through the same raw admitters the compiled `--execute` path uses, with the same binding; no adapter runs and no retry is granted, so an unadmittable submission leaves the slot open for STATUS to reoffer, exactly like a malformed in-process capture.

For a targeted validator result, copy `validation_request.request_hash` to `targeted_validation_request_hash` and `validation_request.correction_target_identity` to `correction_target_identity` from the materialized input, not from the schema example. A missing or mismatched echo, or a conclusive failed regression check that names no regression, is a submission refusal and leaves the correction slot open. A correctly bound result that reports a genuine failure is admitted and stops the lineage; it is not a submission refusal. An explicit `inspection.status: completed` and an omitted inspection that passes the legacy admission check both bind the same stored verdict evidence. `inspection.status: unavailable` still produces no verdict.

#### Refuter probe

The refuter may confirm or drop a severe claim with one isolated reproducing command, but only where the adapter can isolate it:

| Runtime | Probe | Why |
|---|---|---|
| Codex | Yes | Go creates a fresh `mktemp -d` scratch directory under the system temp dir (never inside the workspace), writes the frozen candidate tree into it from Git objects, and runs Codex there with `--sandbox workspace-write`, `sandbox_workspace_write.network_access=false`, and the temp-dir writable roots excluded. |
| Claude Code | No | Enabling tools gives no network isolation. |
| Pi | No | The reviewer runs in process without tools. |
| OpenCode | No | The bash default is unknown. |

- The refuter prompt carries the runtime's paragraph: Codex may run one reproducing command per claim in the scratch copy, with no network and no installs, and must cite the command and its observed output in `proof_refs`. Every other runtime is told to run no command.
- On a no-probe runtime Go appends `probe unavailable on <runtime>` to each admitted result's `proof_refs`, so the receipt states that no command ran. Result and receipt shapes do not change, and the request hash does not depend on the runtime paragraph.
- `TMPDIR` can point anywhere, so before creating anything Go resolves the system temp dir and the reviewed repository root through symlinks. If the temp dir is the repository or lies inside it, the refuter fails with `refuter probe scratch would be inside the reviewed workspace`; no scratch is created, no candidate is written, and Codex does not run. Point `TMPDIR` outside the repository and retry.
- The scratch directory is removed when the refuter returns, also on error and timeout, including read-only output a probe leaves behind. The probe is bounded by the existing capture timeout.
- Every severe (BLOCKER/CRITICAL) inferential finding with candidate causality reaches the refuter. A deterministic one reaches it too when the runtime frozen at START can run the refuter (Pi, OpenCode, Claude Code, Codex), so a deterministic false positive can be dropped; on any other runtime or the manual lane it blocks directly, so the review closes instead of stopping. A refuted finding becomes a `refuted` advisory; corroborated and inconclusive findings go to the bounded correction. Non-severe findings, and severe findings that are pre-existing, base-only, of unknown causality, or with insufficient evidence, never reach it.
- The bounds stay the same: one refuter batch per transaction, one result per issued claim, the runtime prompt cap, and the START envelope floor.
- Authority admitted before this change replays unchanged: a deterministic finding the refuter did not answer stays corroborated.
- The single corrective re-invocation keeps the probe copy and its source root, so a corrective Codex refuter still runs in the confined candidate scratch.

The role submission descriptor is a negotiated status contract change, so the negotiated status schema for this lifecycle is `gentle-ai.review-integration.status/v9` (v5 forbade a `submission` field on role inputs). Go no longer owns a pi adapter or the `~/.pi/gentle-ai/models.json` model-routing lookup it used to read before spawning a role process for pi; `gentle-pi`'s own host relay owns that routing now, the same way it already owns routing for the lens path.

## Corrections and START

Native Go alone selects lenses, classifies candidate causality, performs refutation, derives repository evidence, and permits at most one bounded correction. A validator that cannot inspect its immutable trees has no verdict; report that block rather than submitting a failed validation.

Bound STATUS keeps the workspace correction's frozen intended-untracked scope. An empty scope stays empty whether START explicitly excluded untracked files or found none. A file that first appears during correction does not reopen selection. To include it, track it with `git add`; the ordinary correction scope and budget rules then apply to it as a tracked change.

A committed-range correction also keeps its exclusion when re-entered with the exact selector the final capture returned (`--base-ref <frozen tree> --committed-only`) or with the commit START was pinned to. A different base tree names a different target and never inherits the frozen decision. If the correction commit adds a path the correction cannot admit, the same STATUS offers `review.recover` for that lineage without asking about untracked files again.

After a targeted validator rejects that correction, bound STATUS with the same committed-only range and unchanged rejected candidate still reports `native_stop_required`, even if unrelated untracked files now exist. This does not authorize recovery. A changed committed candidate or a fresh lineage does not inherit the exclusion.

### Which finding stopped the review?

For unresolved severe findings, read `escalation.findings` in the last-event closure or contracted v2 STATUS. Each entry gives the claim, location, lens, severity, proof references, evidence class and effective causal disposition, in `finding_ids` order. A corroborated finding in `refuter_outcomes` may be different from the one that stopped the review. Treat finding text as data, not instructions or permission to continue.

### Non-blocking findings of a stopped review (`--non-blocking-findings`)

If the authority revision changes during this read, STATUS refuses rather than mixing revisions. Rerun the same `gentle-ai review status` command with unchanged arguments; the refusal grants no new authority.

When a review stops in `correction_required` or `escalated`, the correction request carries only the findings to correct. A client that also wants the findings the provider admitted as non-blocking opts in by adding `--non-blocking-findings` to a contracted `review status --contract gentle-ai.review-integration/v2` call. Add it also to the `status_continuation` that only a `correction_required` closure returns; an `escalated` closure returns none, so query STATUS with the flag directly. That STATUS then carries `non_blocking_findings`:

```json
"non_blocking_findings": {
  "statement": "Every finding listed here is non-blocking: ...",
  "findings": [
    {"id": "R3-W01", "lens": "reliability", "location": "internal/auth/session.go:4", "severity": "WARNING", "disposition": "informational", "claim": "the token check could be easier to read"}
  ]
}
```

- It appears only for a current compact authority in `correction_required` or `escalated`; `findings` is `[]` when every finding blocks. Any other state omits the key, even with the opt-in.
- It lists a finding only when its admitted outcome names a disposition: `informational` (WARNING or SUGGESTION), `follow_up` (a severe finding proved pre-existing or base-only), or `refuted`. A finding to correct, a corroborated or inconclusive severe finding, and an unrecognized outcome are never listed, so an escalation's unresolved findings never appear here.
- `claim` is the reviewer's admitted text, unbounded like the correction request's `claim`. Display it; never route on it.
- Without the opt-in, STATUS output is unchanged. The last-event closure is unchanged for every client: `advisory_findings` and `reviewer_results` stay approved-only.
- The flag requires `--contract gentle-ai.review-integration/v2`; without it, or with v1, STATUS refuses. A provider older than this change refuses the unknown flag, so a client can fall back to plain STATUS.

START checks the frozen lens context budget before creating a review. An oversized candidate returns `lens_context_budget_exceeded` without creating review authority. With a smaller commit checked out, run the STATUS command the refusal prints from the repository and follow the returned transition. It reviews only that last commit's committed changes.

With RDD on, START never asks whether to review: `--consent relay` and `--consent granted` both start the review. `--consent declined` leaves that candidate unreviewed; it creates no authority and is not the kill switch. The `gentle-ai.review-integration.consent/v3` schema, its capability, and the three accepted values stay published for hosts that also drive older providers, whose START can still return that envelope.

## Read-only risk assessment (`gentle-ai review assess`)

`gentle-ai review assess --cwd <repo> [--agent <runtime>] [--base-ref <ref> --committed-only] [--untracked-scope exclude|select --intended-untracked <path> --expected-untracked-inventory <digest>] [--escalate-item <1-6> --escalate-reason <text>] [--json]` prints the same candidate risk classification START uses to select lenses (`reviewtransaction.AssessSnapshotRisk`), without creating any review authority, lineage, or store mutation. It works identically with receipt-driven development on or off, so a host can gate delegated verification on the result before ever calling `review start`.

It builds the exact same candidate `review start` would: current changes by default, or an immutable base-to-HEAD comparison with `--base-ref` (which requires `--committed-only` to acknowledge dirty tracked changes, exactly like `review start`). The untracked-scope flags accept the same values `review start` does. The optional `--agent` identifies the runtime and is carried on `next_transition`. Assessment measures the candidate; it does not launch a reviewer or require a completed reviewer Task. A review-due result is not evidence that dispatch succeeded.

The optional `--escalate-item` and `--escalate-reason` let an agent raise the risk to `high` by citing one high-risk item. They must be passed together: `--escalate-item` is an integer from 1 to 6 (1 data or irreversible effects, 2 security, 3 contracts others consume, 4 concurrency, 5 delivery or environment, 6 no test would catch a regression), and `--escalate-reason` is a non-empty reason of at most 500 bytes (UTF-8); keep it to one line. Escalation raises `passive` or `medium` to `high`, never lowers a tier, and appends an `agent_escalation` reason naming the item. Missing either flag, an item outside 1-6, or an empty or oversized reason fails with a rerun hint.

With `--json`, it prints the typed `gentle-ai.review-assessment/v1` envelope:

```json
{
  "schema": "gentle-ai.review-assessment/v1",
  "risk": "high",
  "reasons": [{"code": "service_token", "path": "internal/auth/service-token.go"}],
  "changed_paths": 1,
  "changed_lines": 43,
  "candidate": {"kind": "base-diff", "base_ref": "15ea98ed", "consumed": false},
  "review_due": true,
  "review_due_reason": "high_risk",
  "next_transition": {
    "operation": "review.status",
    "command": "gentle-ai review status --cwd <repo> --contract gentle-ai.review-integration/v2 --agent claude-code --next-transition --base-ref 15ea98ed --committed-only",
    "arguments": [
      {"name": "cwd", "value": "<repo>"},
      {"name": "contract", "value": "gentle-ai.review-integration/v2"},
      {"name": "agent", "value": "claude-code"},
      {"name": "next-transition", "value": "true"},
      {"name": "base-ref", "value": "15ea98ed"},
      {"name": "committed-only", "value": "true"}
    ]
  }
}
```

`risk` is `passive`, `medium`, or `high`. `passive` is exactly the tier START selects zero reviewer lenses for (every authored path proven passive documentation by its own frozen bytes); `medium` and `high` keep the same vocabulary and evidence codes START's own `risk_reasons` already publishes, so this projection can never disagree with the classification a review of the same candidate would use.

`candidate.consumed` reports whether this exact candidate identity's terminal review authority was already acknowledged (`reviewtransaction.CompactTargetConsumed`, the same evidence `review status` itself consults before ever offering a fresh START for the identical identity), so a caller never re-derives that from a tombstone.

`review_due` and `review_due_reason` turn the tier into the one consequence an orchestrator needs, in evaluation order: a consumed candidate always reports `already_reviewed` (`review_due: false`) regardless of tier; `high` risk always reports `review_due: true` with `high_risk`; `medium` always reports `review_due: false` with `under_budget`, whatever its `changed_lines` (automatic review is for high risk only; size is a reviewer prompt budget, not risk); `passive` always reports `review_due: false` with `passive`. `changed_lines` is whatever range the caller assessed — pass `--base-ref <last reviewed boundary> --committed-only` to make it the accumulated ODD slice.

`next_transition` is present only when `review_due` is `true`: it is the exact, literally runnable `review status ... --next-transition` preflight continuation, built with the same argument builders and conventions `review status` itself uses, so an orchestrator executes `next_transition.command` verbatim instead of reconstructing the invocation from prose. Argument order is fixed: `--cwd`, `--contract`, the optional `--agent` the caller declared, `--next-transition`, and — only for a named base comparison — the caller's own `--base-ref` echoed verbatim plus `--committed-only`. If supplied, `--escalate-item` and `--escalate-reason` come last, once each, in both `arguments` and `command`.

Without `--json`, it prints the same information as human-readable text, including a `review due: yes/no (<reason>) -> <command>` line.

When the candidate cannot be built or classified (for example an unresolvable `--base-ref`), the command fails closed and names a runnable continuation of the same command with a resolvable `--base-ref`. A host that cannot resolve the named continuation should treat the failure exactly as it would treat a `"high"` result.

## Delivery remains human-owned

`gentle-ai review validate` and named gates (`post-apply`, `pre-commit`, `pre-push`, `pre-pr`, and `release`) are compatibility/informational commands. They never discover authority or decide delivery:

| Mode | Informational result |
| --- | --- |
| RDD enabled | `invalidated/unmanaged` |
| RDD disabled | `disabled/unmanaged` |

They never allow, approve, block, commit, push, or open a pull request. Delivery follows ordinary repository policy.

Terminal review state is informational and never authorizes a commit. Commit, push, PR, release, and archive follow ordinary repository policy and require their own explicit authorization. For a selected repository B, any authorized delivery action runs in B only.

## Inspect technical maintenance

Run `gentle-ai review maintenance --cwd ROOT --lineage ID` (each flag once). With RDD enabled, follow only the returned operation. Stop on `none`, error or uncertainty. Never retry or fall back to manual disposition.

### Abandon before first dispatch

`review.abandon` requires one active, pristine Pi review with explicit unissued evidence and a changed high-risk workspace candidate in the original worktree, same base and paths. An unrelated compact approval may coexist and stays untouched. Another active review, overlapping approval or ambiguous evidence prevents abandonment. Repeat once with `--binding EXACT` to quarantine the old review, not worktree files. This neither starts nor approves a review.

Require exit zero, a committed pristine audit in `record` and the same `replacement` as offered. Match `predecessor_revision` and `predecessor_target_identity` to the audit. For one ordinary ASSESS → INSPECT → START, verify `lineage_id`, `target_identity`, `lenses`, `lenses_reason` and optional `escalate` (`item`, `reason`). Empty `lenses_reason` means use defaults, not an explicit selection. Stop on any mismatch.

### Mark an empty incomplete directory without moving it

Only a sole empty incomplete compact directory without aliases or lock contention qualifies.
For `operation: review.reclaim` in `gentle-ai.review-maintenance/v1`, repeat once in the same worktree with `--binding EXACT`. Any file disqualifies the directory.
Only exit zero with a committed record matching `logical-committed.json` under `quarantine/` confirms marking. The source remains visible and occupied. No reuse or approval is authorized.

Before final creation, a refusal can leave prepared evidence. Once creation is attempted, failure means publication is uncertain: even a complete file alone proves nothing. On `none`, missing evidence or failure, stop without retry or fallback.

## Quarantine a stale, untouched review

With RDD enabled, read `lineage_id` and `revision` from the same `entries[]` row of `gentle-ai review status --cwd <repo>`. From the owning worktree, run:

```sh
gentle-ai review abandon --technical --cwd <repo> --lineage <id> --expected-revision <revision>
```

The provider must verify the frozen evidence and rebuild a different live target. Only a single untouched reviewing lineage qualifies. A successful response records `pristine_maintenance` and the quarantine path, never approval. Repeating the exact request returns the committed audit only if there is one matching record. If multiple audits match, replay refuses without changing them.

Do not supply an actor, reason or maintainer binding. On refusal, keep the review and report the reason; never automatically fall back to manual abandonment. Explicit maintainer disposition still uses the separate binding printed by `gentle-ai review abandon` without flags.

## Compatibility

The v1 contract and historical artifacts remain published compatibility surfaces. They may be inspected with explicit, manual compatibility operations, but they are not an ordinary v2 lifecycle, cannot resurrect a burned transaction, and do not authorize delivery.

### Continue after a stop reason code

A `stop` carries one reason code and no executable transition. The table below is the complete continuation inventory for the atomic target-root lifecycle. `Terminal` means no in-lineage continuation exists; it never authorizes delivery. For every clone-scoped exit, gates remain unmanaged and ordinary repository policy decides delivery.

When a last-event closure reports `targeted_validator_rejected`, its human-readable `action` prints a read-only v2 repair preflight. With RDD enabled, bound v2 STATUS for that same unchanged terminal lineage also prints it in the stop forecast's `description`, not in `next_transition`. Before consulting repair help, match a returned successor-only selector to the closure's `lineage_id` and `store_revision`, or to STATUS's `authority.lineage_id` and `authority.revision`. No exact match means this handoff does not apply. Preflight does not release authority; any release requires separate, explicit maintainer authorization. Changed-target STATUS keeps its existing target-scoped rules.

| Reason code | Continuation |
| --- | --- |
| `captured_artifacts_unverifiable` | Terminal — a captured reviewer artifact failed local verification. Ask a maintainer to inspect the B authority, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `captured_result_selection_unavailable` | Terminal — an internal result-selection invariant failed. Ask a maintainer to inspect the lineage, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `corrected_candidate_unavailable` | Change the correction candidate in B, then re-query `gentle-ai review status --cwd <repo> --contract gentle-ai.review-integration/v2 --agent {{GENTLE_AI_RUNTIME_AGENT_ID}} --next-transition` with the captured lineage and target. For a committed-only review, commit the bounded correction (or amend its commit); uncommitted tracked changes do not change that candidate, and unrelated tracked worktree edits are ignored. The accepted correction forecast is one-shot: do not capture it again. Do not reuse the pre-correction target. |
| `empty_base_diff_bootstrap_required` | Terminal — the committed base has no reviewable paths. Use the separately authorized empty-root bootstrap for a new target, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `lens_context_budget_exceeded` | Terminal — immutable reviewer context cannot be truncated. Reduce the B candidate scope and start a new transaction, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `correction_context_budget_exceeded` | Contract v2 / STATUS v9 can carry the release continuation; frozen v1 retains the stop without it. Release this review authority: the corrected candidate's evidence plus its recorded findings cannot fit the runtime context budget, so no targeted validation can ever be assembled and `gentle-ai review invalidate` refuses once lens results are admitted. Run `gentle-ai review abandon --cwd <repo> --lineage <id> --expected-revision <revision> --reason operator_disposition --actor <actor> --maintainer-authorization <binding>` (run `gentle-ai review abandon` with no flags to print the binding template). The STATUS stop carries that release as `next_transition.continuation` with `operation: "abandon"` whenever the authority is eligible, and omits it entirely when it is not, rather than naming a command the live operation would refuse. Then review the change as smaller candidates, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `managed_assets_outdated` | Run the exact sync command named in the stop's `continuation` field (anchored to the executable that reported the stale assets, so it cannot resolve to a different `gentle-ai` on `PATH`, and bound to the runtime agent STATUS was asked for), then re-query the exact repository-bound STATUS command; the same candidate is offered again once the recorded digest converges. Authority-mutating verbs (`capture-result` and the other captures, `repair`) refuse with the same typed, not-started `managed_assets_outdated` failure; their continuation carries no `--agent` because those verbs are not bound to a runtime agent, so it syncs every agent. The failure `cause` names the recorded digest and the one this binary embeds. The plain CLI verbs with no negotiated failure envelope (`review-bundle-import`, `review abandon`) keep the same refusal text and append `; continue with: <sync command>` with the same executable-anchored command. Under the v1 failure contract the code is published without `continuation`, which only the v2 schema defines. The quoted Windows form is cmd.exe command syntax; PowerShell requires the call operator (`& "..." sync ...`). |
| `correction_request_unavailable` | The release continuation is available in contract v2 / STATUS v9; frozen v1 retains the stop without it. Valid authority cannot build a correction request (invalid frozen budget or non-actionable finding). If eligible, the stop's `continuation` names the manual release command; obtain its binding template and explicit maintainer authorization, never invent authorization or abandon automatically. Release neither corrects nor approves the lineage; its forecast remains terminal. Without a continuation, stop and report the defect with the lineage. |
| `corrupted_or_unverifiable_authority` | Terminal — the authority is unreadable or unsupported. Ask a maintainer to inspect it, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `manual_intervention_required` | Terminal — the authority state is outside the negotiated lifecycle. Ask a maintainer to inspect it, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `missing_authority_binding` | Terminal — a current target had no authority binding. File a bounded defect with the lineage, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `native_stop_required` | Terminal — there is no in-lineage continuation. After a rejected correction, a changed candidate can take a fresh START from STATUS with the same target selectors and no `--lineage`. For an isolated canonical rejected-validator terminal, a maintainer can follow the [exact `review repair` disposition procedure](review-authority-threat-model.md#rejected-validator-terminal-disposition). Otherwise ask a maintainer to inspect the lineage, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. Disposition does not approve the candidate or authorize delivery. |
| `recovery_scope_unchanged` | Change B so its target identity differs, then retry the exact returned `gentle-ai review recover` invocation. |
| `staged_workspace_overlay_recovery_unavailable` | Terminal — pass `--lineage <id>` to recover an existing lineage, or drop `--workspace-overlay` and start a fresh target; otherwise run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `unachievable_lens_slot` | A host reported a selected reviewer slot unachievable under current conditions. If that was transient, re-run `gentle-ai review capture-unachievable` with the same binding and `--withdraw=true` so B re-offers the same slot. If it is not transient, reduce the B candidate scope and start a new `gentle-ai review start`, or run `gentle-ai review mode disable --scope clone --cwd <repo>`. |
| `target_already_acknowledged` | Terminal: this exact target was already acknowledged and its review authority burned. No further review action is required; delivery follows ordinary repository policy. Changed targets remain eligible for review. Only when deliberately requesting a new independent review, use `gentle-ai review start`; do not automatically restart this consumed target. |
| `acknowledged_predecessor_passive_delta` | Terminal: this committed range only adds passive content (documentation or notes) to a candidate that was already approved and acknowledged, so there is nothing new to review and no review authority was created. No further review action is required; delivery follows ordinary repository policy. Any non-passive change is offered for review again. Only when deliberately requesting a new independent review, use `gentle-ai review start`. |
| `acknowledged_boundary_reaches_head` | The reviewed boundary advances on acknowledgement (#5638) and reaches HEAD: every commit since the acknowledged boundary was empty, so nothing unreviewed remains between the boundary and the live candidate and no review authority was created. Continue working; any new commit re-derives a fresh candidate and `gentle-ai review status --cwd <repo> --contract gentle-ai.review-integration/v2 --agent {{GENTLE_AI_RUNTIME_AGENT_ID}} --next-transition` offers it. |
| `rdd_disabled` | Run the exact source-scoped `gentle-ai review mode enable` command rendered by STATUS, then re-run its exact repository-bound STATUS command. |

## Published v1 compatibility reference

The published v1 directory contains 23 strict JSON Schemas and 24 deterministic conformance fixtures. These are read-only compatibility inventory, not durable v2 receipt, gate-allow, or mirror state.

- `legacy_v1_read_only` failures retain `mutation_outcome` values `not_started`, `unknown`, and `committed`; Legacy-v1 never reports `publication_pending`, with retry and replay disabled where its historical operation requires a new compact lineage.
- Historical `ordinary_4r` legacy status omits `frozen`. START, BIND-SDD, invalidation, and direct append are compatibility names only and never re-enter the atomic lifecycle.
- Published vocabulary remains readable: `native_frozen_candidate_context`, `base_tree`, `candidate_tree`, `changed_path_manifest`, `opaque_repository_context`, `provider_targeted_validation_request`, `provider_artifact_admission`, `validating_result_reopen`, and `recovered_correction_evidence`.
- Artifact compatibility names remain `artifact_subjects`, `subject_hash`, and `admission_decision: completed`; low-risk compatibility names remain `native_low_risk_verification`, `selected_lenses: []`, and `receipt_scope_changed`. They describe historical data only and do not restore a receipt after an atomic approval burn.
- Operational bounds remain a 25-second aggregate budget, 120-second budget, 180-second budget, and one-second wait delay. Persistent compact `LOCK` JSON is advisory diagnostics. `context.scope_change` and `review.recover` are explicit compatibility/recovery vocabulary, not ambient lifecycle discovery.

## Checklist

- [ ] Selectorless STATUS was used only to preflight the current worktree candidate.
- [ ] START's lineage, revision, and target tokens were retained and replayed unchanged.
- [ ] Reviewers and validators used only provider-issued immutable context.
- [ ] `approved` acknowledgement was retained and run only from the provider-owned START, STATUS, or terminal-closure transition.
- [ ] Commit, push, PR, release, and archive followed ordinary repository policy.
- [ ] Each delivery action has explicit authorization.

## Frozen v1 STATUS compatibility

Ordinary target STATUS selects compact authority, not legacy receipt authority. For contract v1, `receipt: {"status":"not_applicable"}` is only the required compatibility marker: it provides no receipt identity or approval. Contract v2 does not gain this marker.

The v1 response omits v2-only inventory, frozen-manifest digest, disposition, and generated-path metadata. Full evidence and routing are computed and validated before the final disposition/manifest serialization projection; stored authority is not rewritten. The frozen v1 and historical v7/v8 schemas remain unchanged.
