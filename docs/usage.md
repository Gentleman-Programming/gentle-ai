# Usage

> [!NOTE]
> These docs track `main`, which may include unreleased changes. For what has shipped, see the [latest release](https://github.com/Gentleman-Programming/gentle-ai/releases/latest).

← [Back to README](../README.md)

---

## Organic Driven Development (ODD)

ODD keeps the existing explore → implement → proportionate checks flow. For substantial, authorized implementation, the agent automatically creates one feature document after exploration; you do not need to request task tracking or choose a storage mode. Small, understood work creates no durable task artifacts. Explanation, investigation, and proposal-only requests remain read-only.

### The ODD protocol

ODD runs by default on every request, in every configured runtime, without you asking for a workflow, a plan, or task tracking.

1. **Authorize** — establish whether the request authorizes a change; read-only work stays read-only.
2. **Explore** — explore the existing code and requirements first, proportionately to the request.
3. **Resolve uncertainty** — optional research for a named uncertainty, at most one assumption challenge for a high-consequence unproven premise, and a routed decision: continue when no human decision remains; otherwise the available compatible tool that represents it asks, and text only for a genuinely open clarification or no usable compatible interface. Independent ordinary decisions batch when the interface supports it, and provider consent keeps its closed lossless protocol and text is never its approval ([how decisions are asked](trigger-rules.md#asking-for-a-decision)).
4. **Classify** — by task size: small when understood, risk is contained, and the work could be resumed from the request plus `git diff`; large only when that resume test fails. Counts of files, commands, tests, fixes, or a requested todo list never decide it.
5. **Track before the first write** — for substantial work, create the feature document and its Engram mirror before the first source write, and tell you in one line which document was created and how many tasks it holds.
6. **Implement task by task** — route each task through the smallest useful topology with the default applicable test-first policy and applicable checks; check items off only with observed proof. Work units are committed in reviewable slices of about 400 authored changed lines on the feature branch (branch first when on the default branch), with tests and docs alongside the behavior and a Conventional Commit message; a unit whose Risk line names a high-risk item gets its own commit so native review can take it alone, and the last slice closes the feature. The feature document records the commit that holds each task as evidence.
7. **Close** — report the verified outcome, every failed or pending check, and the next step. The native review candidate is a work-unit commit or a PR slice, never a TODO checkbox and never the accumulated feature branch.

- **One feature document:** `odd/tasks/<feature-name>.md` is the specification subagents read by reference, in a fixed order: a short header; `## Specs` with numbered `S#` that quote your exact strings, error messages, and examples verbatim, plus acceptance criteria and checks; `## Tasks` with one line per task (stable ID, linked `S#`, route, commit); and `## Log` last, where `L1` is your original request verbatim and later corrections, evidence, and rationale are appended. A requirement change rewrites only the affected spec and reopens only its task. Project-scoped Engram topic `odd/<feature-name>/tasks` mirrors the full current document and file locator.
- **Handoffs:** workers receive a reference to the document, their task, and its `S#`, never a paraphrase of your request; they read until `## Log` and report which specs they covered. Verify reads the whole document, runs the spec's examples you authorized, against isolated state when they mutate data, and returns a verdict per spec. A failure you report is reproduced before anyone decides it already works.
- **Task size:** about 400 authored changed lines (additions plus deletions) per task is only a planning heuristic, not a task acceptance criterion, hard cap, counter-trigger, automatic stop, forced split, or RDD trigger. Keep the smallest coherent behavior with its tests and docs. If the correct, clear solution naturally exceeds it, briefly explain why and continue without size-only rework loops. Never delete spaces, blank lines, or comments for cosmetic savings, omit tests, minify, add gratuitous abstractions, or split artificially. Forward the same advisory-only instruction to delegated subagents. Existing repository policy and separate PR size gates remain unchanged.
- **Changes:** accepted user, review, or verification changes update affected intent and tasks together, preserve valid completed and unrelated work, and add new tasks or reopen invalidated tasks with a reason. Findings alone do not authorize expansion or automatic acceptance; routine corrections stay with their tasks. Checkoffs require observed outcomes and applicable proof; they are not approval or a review receipt. New business scope still needs your authorization.
- **Tests:** test-first applies by default when a relevant runnable deterministic test and a clear expected outcome exist: observed RED before implementation → GREEN → REFACTOR; otherwise explain the exception and run proportionate functional checks. Write one RED test per requested rule, covering the cases that rule names and asserting its observable effects (output, exit code, persisted data) through the public interface. For every existing command or option the change touches (it shares the changed code), add one test proving its previous behavior still holds; add no other cases. Before finishing, run each existing command that shares the changed code with the new or changed input against the previous code (`git stash` or a copy of HEAD) and against the change, comparing stdout, stderr, and exit code; any difference nobody asked for is a regression to fix and pin with a test. Shared state (a record, list entry, file, or setting other commands also create or read) goes through the existing function that already handles it, keeping its invariants (ordering, uniqueness, validation, normalization); writer prompts name those helpers. Update help text and docs for any changed command, option, or message. Record the runner in the feature document and forward the policy and runner to every implementation worker; never invent a runner.
- **Checking:** run applicable functional checks per task; a TODO checkbox does not trigger a review cycle. The native review candidate is a work-unit commit or a PR slice, never a TODO checkbox and never the accumulated feature branch. After each work-unit commit, when RDD is enabled, assess it with `gentle-ai review assess --cwd <repo> --agent <runtime> --base-ref <last reviewed boundary> --committed-only --json` and read `review_due` and `review_due_reason` from the returned envelope. When `review_due` is `true` (`high_risk`), execute the returned `next_transition.command` verbatim — it is the exact preflight STATUS invocation for the same `--base-ref`/`--committed-only` selectors — and follow the transitions it returns; the reviewed boundary advances to this commit once that review is acknowledged. When `review_due` is `false`, record the reason (`passive`, `under_budget`, or `already_reviewed`) and continue: a `passive` commit needs no review and the boundary advances immediately, an `under_budget` medium commit (medium risk is not reviewed automatically; the name is a frozen wire spelling, not a size cap) stays pending in the slice until a high-risk commit closes it or the user asks for review, and `already_reviewed` means this exact range is already covered by terminal authority. When a high-risk unit follows pending `under_budget` commits, close the open slice first, assessing and reviewing it as the slice, so the high-risk commit is then reviewed alone against the new boundary. The first boundary is the branch point, and every reviewed boundary becomes the next base. Record the assessed tier and outcome per commit: `review_due`/`review_due_reason`, or the transition's acknowledged/declined/unavailable outcome. Existing risk, consent, and authority stay unchanged; never infer low risk from a failed assessment. Never skip an existing delivery gate.
- **Delivery:** at feature-document creation, forecast authored changed lines (additions plus deletions, generated files excluded) from the task list, and keep a running count from work-unit commits. Choose one delivery strategy per feature: `ask-on-risk` (default), `auto-chain`, `single-pr`, or `exception-ok`. When the forecast or running count exceeds about 400 authored changed lines, apply the chosen strategy only when you ask to publish (push or PR), never before a local work-unit commit; local commits stay separate from publishing. `ask-on-risk` asks once for the chain strategy (`stacked-to-main` or `feature-branch-chain`); `auto-chain` asks only for a missing chain strategy and slices automatically. Cache both choices, and record slice boundaries (which commits each PR holds) in the feature document. Resolve the `work-unit-commits` and `chained-pr` skills by registry name before planning or creating any PR.
- **RDD:** when enabled, native candidate risk assessment comes first: passive/low stays silent with structural checks, and no reviewer; medium/high runs the native review plan when it is due or you ask for it, without asking whether to review. If you say to leave a candidate unreviewed, that candidate continues under ordinary policy. Disabled RDD never starts or prompts; ordinary checks remain. This is prospective change risk, not defect severity or a model-selected threshold. Failed assessment never implies low risk; existing native continuations and authority still apply.
- **Resume:** before implementation or resume, the parent reads the full feature-specific Engram observation and actual task file, reconciles current code and evidence, and passes the locator, task IDs, and linked specs; the worker reads the document until `## Log` before edits. Read back both writes: they are not atomic. If Engram is unavailable, keep local progress and report the pending mirror; preserve conflicting versions rather than silently overwriting one.
- **Uncertainty:** research is optional, and a concise proposal is useful only for a real decision. A high-consequence unproven assumption can receive one independent read-only challenge—even in a small security-critical change. Deterministic failures need fixes, not debate; native RDD claims stay with its own refuter.

### Why ODD is the development workflow

ODD keeps intent, progress, and evidence in one feature document for substantial work. Small work needs no durable task artifacts.

### Research depth without a new phase

ODD research establishes the problem, intended outcome, constraints, and current evidence, then inspects relevant code. Depth adapts to uncertainty and consequence: no fixed questionnaire or mandatory rounds. Only real unresolved product decisions prompt a focused user question, one at a time with a stop/wait; delegated workers return gaps to the parent rather than assume choices.

Questions needing external evidence use available authorized documentation/web tools, preferably primary sources. Findings attribute material claims to URLs or code locations and distinguish verified facts, assumptions, contradictions, freshness, and gaps. The concise handoff includes a recommendation, tradeoffs, open questions, and implementation implications. A proposal is needed only for a real decision; unavailable tools are disclosed, never invented, and only unsafe decisions dependent on missing evidence pause.

When delegated, these instructions go to an existing fresh general exploration/research worker. Research stays read-only and introduces no new runtime command or persistence gate.

```mermaid
flowchart TD
    A[Request] --> B{Implementation authorized?}
    B -->|No| C[Explore or explain without task artifacts]
    B -->|Yes| D[Explore existing code]
    D --> E{Research useful and selected?}
    E -->|Yes| F[Scoped research]
    E -->|No| G[Resolve real scope decisions only]
    F --> G
    G --> H{High-consequence unproven premise?}
    H -->|Yes| I[One independent assumption challenge]
    H -->|No| J{Substantial implementation?}
    I --> J
    J -->|Yes| K[One feature document and full Engram mirror]
    J -->|No| L[Small work without durable task artifacts]
    K --> TT[Resolve applicable test-first policy and runner]
    L --> TT
    TT --> M[Implement next authorized task]
    M --> N[Applicable proportionate checks]
    N --> Q[Record truthful results]
    Q --> QC[Commit work units in reviewable slices, high-risk units alone]
    QC --> R{Tracked feature?}
    R -->|No| O{RDD user-enabled at work-unit commit boundary?}
    R -->|Yes| T[Update intent, tasks and full mirror]
    T --> U{Work remains or requirements changed?}
    U -->|Yes| V[Revise affected tasks within authorized scope]
    V --> M
    U -->|No| O
    O -->|Yes| P{Native candidate risk assessment}
    O -->|No| AB[Ordinary checks and policy]
    P -->|Passive or low| AC[Silent structural checks; no reviewer or prompt]
    P -->|Medium or high| AD{Review due, or user asked?}
    P -->|Unavailable| AE[Follow native continuation; never assume low]
    AD -->|Yes, starts without asking| AF[Native review plan and authority]
    AD -->|No, or left unreviewed by the user| AB
    AC --> Y[Existing native authority and delivery gates]
    AF --> Y
    AB --> Y
    Y --> AG{Running authored lines over 400?}
    AG -->|Yes| AH[Apply delivery strategy: chained PR slice]
    AG -->|No| S[Deliver]
    AH --> S
    W[Resume interrupted feature] --> X[Read full memory and task file; reconcile evidence]
    X --> TT
```

ODD adds shared agent guidance, not a mandatory planning phase. Instruction tests establish delivery, not autonomous compliance with every create/update/resume step. Existing risk-based functional checks and the user-owned RDD switch are unchanged; ODD never enables RDD.

### Check a native delegation

A global install or `gentle-ai sync` for a configured host registers `gentle-ai odd hook` in Claude Code’s `~/.claude/settings.json` or Antigravity’s independent `~/.gemini/config/plugins/gentle-ai-odd/hooks.json`. No Engram selection is required. Workspace installs and syncs do not register these hooks. If the command is not pinned to an absolute path, make sure `gentle-ai` is on the host’s PATH, including from the plugin directory.

Pipe one PreToolUse event to the hook. This example returns a Claude Code denial because the worker has no edit scope:

```sh
printf '%s\n' '{"hook_event_name":"PreToolUse","tool_name":"Agent","tool_input":{"subagent_type":"odd-worker"}}' | gentle-ai odd hook --agent claude-code
```

Use `--agent antigravity` for `invoke_subagent` events and for Gentle Shell’s `run_agent`, which arrives as `call_mcp_tool`. The hook checks every entry in `toolCall.args.Subagents`, or the `task` of `run_agent`. Both hosts use the event’s absolute `cwd` as the project root. A denial applies to the whole call. Otherwise the hook returns `{}`, **not** permission. Unrelated calls, Claude child events, malformed input and events over 1 MiB get no decision.

Identify the class by exact name (Claude `subagent_type`, Antigravity `TypeName` or `Role`) or start the prompt with `ODD role: odd-worker` or `ODD role: odd-verify`.

- **Worker:** Name an existing regular file and task on one line, e.g. `Spec: odd/tasks/search.md, T2, S1-S3`. Under `## Allowed edit surfaces`, list one repository-relative path or narrow glob per line, e.g. `src/**/*.go`. Antigravity workers in one call must have disjoint literal path prefixes, even with specs. Only a batch consisting entirely of two or more such workers can omit the spec.
- **Verifier:** Supply the same spec line or a declaration such as `Risk: item 3` (items 1–6). The hook checks explicit `Baseline:` and `Candidate:` commit IDs with local Git. It never runs probe commands.

### Check an OpenCode adapter event

Global install and `gentle-ai sync` manage `plugins/odd-runtime.ts` for OpenCode, independently of telemetry and native review. Keep `gentle-ai` on OpenCode’s PATH. The plugin checks root-session handoffs before dispatch and appends reminders under `[Gentle AI ODD]` to successful text results. It does not change tool permissions.

The plugin passes marked `gentle-ai-worker` prompts and verifier prompts to the local CLI, not explorer, command-only or reviewer prompts. For reminders it sends metadata only. If the session or user request cannot be identified, the corresponding check is skipped. A missing executable, timeout or malformed response leaves the call unchanged. See [OpenCode compatibility](opencode-compatibility.md#odd-runtime) for host limits.

Use `gentle-ai odd hook --agent opencode` with one normalized JSON event, not a raw plugin callback. This local example returns a denial because the worker has no edit scope:

```sh
printf '%s\n' '{"event":"before","cwd":"/","tool":"task","agent":"gentle-ai-worker","prompt":"ODD role: odd-worker\nImplement search"}' | gentle-ai odd hook --agent opencode
```

Send one V1 `task` or V2 `subagent` per `before` event with the absolute project `cwd`. The same role markers and admission rules apply, without a parallel exception. The name `gentle-ai-verify` identifies a verifier. For `gentle-ai-worker`, use the first-line worker marker for edits; the name alone also covers command-only work.

For `after`, send only successful root calls with a trustworthy user message ID, for example `{"event":"after","sessionID":"s","requestID":"user-1","callID":"c","tool":"read","bytes":123}`. Send the UTF-8 byte count (integer, 0–2,147,483,647), not the output. IDs, tool and agent names must be nonblank and at most 512 bytes each. Only V1 `todowrite` can include a status snapshot such as `"todos":[{"status":"pending"}]`.

The adapter receives `{}` (no decision), `{"decision":"deny","reason":"…"}` or `{"additionalContext":"…"}`, never permission. Malformed events and inputs over 1 MiB return `{}`.

### Native exploration and todo reminders

Gentle Shell GPUI sets `GENTLE_AI_TODO_HOST=gpui` only when generating its isolated agent configuration. Claude Code uses `TodoWrite`. GPUI's Antigravity plugin runs `gentle-ai odd hook --agent antigravity --gpui`: successful `update_steps` calls replace the plan, and only `done` closes a step. An empty list clears it. Reminders use that panel state, never `task.md`. The hook stores no step text and does not draw the panel. Standalone installs use the rules below.

The hook adds context, never starts a worker or blocks Stop. For example, the fourth successful lookup in one request prompts the assistant to use one configured explorer. A plan with pending or active work gets one reminder after four **tool-active turns** without an update. Five calls in one turn still count as one. Updating the plan resets the reminder; finishing it silences it.

| Host | Request and delivery | Observable work |
|---|---|---|
| Claude Code | Parent `UserPromptSubmit` starts a request and reports any stale plan from the preceding turn. Without a confirmed model-turn ID, each prompt interval counts at most once. `PostToolUse` can return exploration context immediately. | `Read`, `Grep`, `Glob`, `WebSearch`, `WebFetch`, CodeGraph query/explore and Engram search/get_observation/context. Tracks `TodoWrite` and visible `TaskCreate` IDs and `TaskUpdate` statuses. |
| Antigravity CLI 1.6.7 | `PreInvocation` number 0 starts a request. Increasing numbers delimit model turns. `PostToolUse` only records calls; the next `PreInvocation` injects context. A new request drops any undelivered exploration notice. | `view_file`, `view_file_outline`, `view_code_item`, `list_directory`, `grep_search`, `find`, `code_search`, `search_web`. Checks only a regular, non-symlink `task.md` up to 64 KiB in the host artifact directory. Changes reset the counter; `- [ ]` and `- [/]` are open, `- [x]` is done. |
| OpenCode adapter | The first successful root call with a new user message ID starts a request and checks the previous turn. Further calls in that request do not advance the turn. The runtime ignores delayed calls from the last 128 closed requests per session, identified by hashed message IDs. | `read`, `grep`, `glob`, `webfetch`, `websearch`. V1 can report `todowrite` statuses; V2 has no todo signal here. |

Discovery counts distinct successful call IDs once per request. Claude Code and OpenCode also trigger above 40,000 cumulative UTF-8 bytes of exposed text. Claude Code counts strings, text blocks, file content or result text. OpenCode supplies the count. Antigravity exposes no result bytes. The runtime does not inspect transcripts or infer shell commands.

Tracking is best effort. The private `odd-runtime` folder under Gentle AI state stores counters, flags and hashes, not prompts, raw IDs, paths or tool content. It tracks up to 256 calls per request and 128 open task IDs per session. Missing events, lock contention or eviction from the 4,096 session slots can lose reminders.

Gentle Shell (the `gentle-pi` package) owns its separate ODD prompt delivery. Updating Gentle AI's shared renderer does **not** establish Pi parity; parity requires observing the same file, memory, update, and resume behavior in Pi, not merely matching prompt text.

---

## Persona Modes

| Persona   | ID          | Description                                                                       |
| --------- | ----------- | --------------------------------------------------------------------------------- |
| Gentleman | `gentleman` | Teaching-oriented mentor persona — pushes back on bad practices, explains the why |
| Neutral   | `neutral`   | Same teacher, same philosophy, no regional language — warm and professional       |
| Custom    | `custom`    | Keep your existing persona/config unmanaged — gentle-ai does not inject a persona |

`custom` is a compatibility/ownership choice, not a persona editor. Use it when you already have your own persona instructions and want gentle-ai to leave them alone.

---

## Interactive TUI

Just run it — the Bubbletea TUI guides you through agent selection, components, skills, presets, and managed uninstall flows:

```bash
gentle-ai
```

Automatic update checks at TUI startup have a six-hour cooldown. A skipped or failed check does not label `Upgrade tools` as `(up to date)`; that label requires a completed successful check. Opening `Upgrade tools` or `Upgrade + Sync` after a skipped or failed check fetches fresh version information without waiting for the cooldown. If you enter either screen while the startup check is still pending, a skipped or failed result triggers one fresh check; a failure of that forced check does not start another automatic retry. Release advisories are fetched independently and do not determine update availability.

The uninstall flow is also available from the TUI menu. It lets you:

- select one or more configured agents
- select which managed components to remove (for example `persona` or `context7`)
- confirm the exact uninstall scope before applying changes

Before any managed file is modified, `gentle-ai` creates a backup snapshot so the configuration can be restored later if needed.

### Receipt-Driven Development during installation

Before the final installation confirmation, the customizable installer explains Receipt-Driven Development (RDD) and asks you to choose **RDD ON** or **RDD OFF**. RDD records bounded, independent review evidence for a frozen change candidate and supports a bounded correction process. It can add review time and model cost.

The selection defaults to ON when no global preference exists; choose **Disable RDD** to opt out. An existing explicit global OFF remains selected. You can return from the confirmation screen to revise it. Gentle AI saves the selected global setting only after installation succeeds; an interrupted or failed installation leaves it unchanged. Existing clone-local overrides remain unchanged, so a clone's effective mode can differ from the global setting. RDD evidence does not authorize commits, pushes, pull requests, or releases; ordinary repository policy still governs delivery.

### Telemetry during installation

The screen where you confirm the installation shows whether anonymous telemetry is on and links to the [privacy policy](privacy.md). Press `t` to turn it off or back on. The choice is saved when you confirm, before anything is installed; leaving the screen saves nothing. If `DO_NOT_TRACK`, `GENTLE_AI_TELEMETRY=0`, or `CI` already turns telemetry off, the screen says so and offers no switch.

### Disable TUI spinner animation

Set `GENTLE_AI_NO_ANIMATION=1` to keep TUI spinner frames static:

```bash
GENTLE_AI_NO_ANIMATION=1 gentle-ai
```

This disables only spinner animation; install, update, sync, and uninstall operations continue normally. Unset the variable, or use any value other than `1`, to keep the default animation behavior.

---

## CLI Commands

### install

First-time setup — detects your tools, configures agents, injects all components. When installing a single agent with `--agent X`, gentle-ai **merges** the new agent into the existing `installed_agents` list in `state.json` and **preserves** any existing `model_assignments` — it does not overwrite the full state.

```bash
# Full ecosystem for multiple agents
gentle-ai install \
  --agent claude-code,opencode,gemini-cli \
  --preset full-gentleman

# Minimal setup for Cursor
gentle-ai install \
  --agent cursor \
  --preset minimal

# OpenClaw setup after installing OpenClaw manually
gentle-ai install \
  --agent openclaw \
  --preset full-gentleman

# Pick specific components and skills
gentle-ai install \
  --agent claude-code \
  --component engram,skills,context7,persona,permissions \
  --skill go-testing,skill-creator,branch-pr,issue-creation \
  --persona gentleman

# Dry-run first (preview plan without applying changes)
gentle-ai install --dry-run \
  --agent claude-code,opencode \
  --preset full-gentleman
```

Cursor's managed `gentle-ai.mdc` rule includes YAML frontmatter with `alwaysApply: true`, so its guidance applies to every Agent conversation. Install verification checks this activation metadata as well as file existence, and requires the entire frontmatter to be one valid YAML document (no additional documents or malformed trailing content). Run `gentle-ai sync --agent cursor` to repair rules generated by older versions; sync retains appended managed sections and does not duplicate the frontmatter.

### skill-registry refresh

Refresh the project-local skill registry used by orchestrators before they delegate work:

```bash
gentle-ai skill-registry refresh
gentle-ai skill-registry refresh --force
gentle-ai skill-registry refresh --cwd /path/to/project --quiet
```

The command scans project skills first (`skills/`, `.opencode/skills/`, `.claude/skills/`, `.trae/skills/`, and other supported workspace roots), then global agent skill directories. Project-local skills win over same-name global skills; `list` shows the same disk winners without writing.

Every refresh rescans disk and compares the rendered bytes with `.atl/skill-registry.md`; even `--force` leaves identical bytes untouched. The adjacent `.atl/.skill-registry.cache.json` is a repairable SHA-256 hint, not authority to skip the scan. `--quiet` suppresses output, `--no-gitignore` leaves `.gitignore` alone, and the project-root guard still applies.

Codex, Claude Code, and OpenCode installs wire this command into startup/plugin hooks. Upgraded Pi and Gentle AI share the disk index for the same project, home, and `CODEX_HOME`; Pi adds session-only runtime skills to its own effective view, not the file. Upgrade both writers before expecting convergence: older binaries or different homes can produce different indexes.

See [Skill Registry](skill-registry.md) for the full index-first flow and diagrams.

### Community Tools

The installer’s **Community Tools** screen offers opt-in integrations that are never selected by a preset or detection.

### sync

Refresh managed assets to the current version. Run it after replacing or upgrading the `gentle-ai` binary, including with `brew upgrade`, `gentle-ai upgrade`, or `go install`. It does NOT reinstall binaries (engram, GGA) — only updates managed prompts, skills, MCP configs, and agent guidance.

GGA sync preserves your existing literal provider, even if selected agents change. With only unmapped agents (such as Pi or Cursor), or no selected agents, it also preserves the entire existing config byte-for-byte: custom patterns, timeout, comments and formatting remain intact while the starter `AGENTS.md` can refresh. Mapped selections still regenerate managed defaults while retaining the literal provider; this is not a general config merge.

A missing provider is initialized only from a known agent mapping—never a Claude fallback. If both provider and mapping are missing, set a literal `PROVIDER='your-provider'` in the config path printed by the notice, or select a mapped agent, then rerun `gentle-ai sync`. Dynamic, duplicate, malformed, or unsupported shell assignments leave the whole config unchanged and print manual guidance, including on no-op repeats; Gentle AI never evaluates shell config. Runtime/template refresh can continue. Install notices appear once in CLI output or the TUI completion screen's manual actions. See [GGA behavior](components.md#gga-behavior) for mappings and examples.

When no managed files change but manual actions remain, sync reports `No managed files changed; review the manual actions below.` The listed actions explain what was preserved or skipped; this summary does not imply a native agent was preserved.

Managed reviewer and runtime assets are version-bound to the binary. Until sync succeeds, review lifecycle operations fail closed when managed writer provenance is missing or mismatched.

#### Symlinked configuration files

Install, sync, and uninstall support prompts and settings that are symlinks, as GNU Stow and dotfiles repositories create them. Gentle AI edits the file the link names, keeps the link and the file's permissions, and sync reports the real file it updated.

- The link must resolve to an existing regular file inside your home directory, or inside the project for `--scope workspace`. Any other link is refused and its target is not changed.
- The OpenCode and Kilocode settings file (`opencode.json` or `opencode.jsonc`) must still be a regular file.
- Agents whose persona replaces the whole prompt file (for example Gemini CLI, Cursor, Qwen Code, and GitHub Copilot) still refuse a symlinked prompt, because writing through it could discard content other tools keep there.
- Links to skill directories and to files Gentle AI owns entirely, such as output styles, visual themes, the Codex Engram instruction files and the GGA configuration, are not covered.
- Use one prompt file per agent. If two agents link to the same file, each one rewrites the other's managed sections; sync prints a warning when it updates such a file.
- If a configuration file's own link changes after uninstall takes its backup, uninstall refuses to edit that file and reports it, because the backup does not hold it. This does not cover a link on one of its parent directories, and install and sync do not make this check.
- When uninstall removes everything from a linked file, it leaves the file empty (`{}` for JSON) instead of breaking the link.

> **Important:** `gentle-ai sync` updates the agents recorded as installed by Gentle AI™, not every AI agent config directory on your machine.
>
> Gentle AI stores your selected install targets in `~/.gentle-ai/state.json`. Future `sync` runs use that stored selection so Gentle AI does not accidentally write into tools you did not choose to manage. If you rerun install and select only one agent, that new selection becomes the default sync scope.
>
> Before syncing, you can preview the active scope with `gentle-ai sync --dry-run`. If you want to sync agents outside the stored selection, pass them explicitly with `--agent`.

```bash
# Preview which agents sync will update
gentle-ai sync --dry-run

# Sync the agents currently registered in ~/.gentle-ai/state.json
gentle-ai sync

# Sync specific agents only
gentle-ai sync --agent claude-code --agent opencode

# Refresh OpenClaw workspace instructions and MCP config
gentle-ai sync --agent openclaw
```

Sync keeps skills you wrote or edited under a name Gentle AI manages, and reports each one. See [Your own skills under the same name](components.md#your-own-skills-under-the-same-name).

Sync is safe and idempotent — running it twice produces no changes the second time. When files change, the summary reports the changed file count and lists the changed file paths.

For Claude Code and Codex, user-global install and sync keep the always-loaded core in `~/.claude/CLAUDE.md` or `~/.codex/AGENTS.md` and place the on-demand orchestrator modules it references (for Claude Code, only the review lifecycle) under `gentle-ai/orchestrator/` in the same directory. This is the default global layout; there is no extra flag. Workspace-scoped guidance remains one monolithic file. See [Claude Code orchestrator modules](rollback.md#claude-code-orchestrator-modules) and [Codex orchestrator modules](rollback.md#codex-orchestrator-modules) for ownership and rollback behavior.

OpenCode sync keeps retired SDD prompt files while remaining settings entries still reference them, including customized agents. It validates `{file:...}` references in the selected settings document and, for global sync, both global `opencode.json` and `opencode.jsonc` files. Relative paths resolve beside their settings document; `~/` resolves under your home directory. An empty `{file:}` stays literal text, not a file reference. Windows UNC, device-namespace (`\\.\`, `\\?\`), and NT object-manager (`\??\`) paths are rejected before their targets are inspected. A missing target or rejected reference fails sync and rolls back its managed changes. Restore the named file or correct its reference, then rerun `gentle-ai sync --agent opencode`.

`sync` refreshes the managed component set for the selected agents. It does not support `--component`; use `--include-permissions` or `--include-theme` for the opt-in components that are excluded from the default sync scope.

After upgrading the binary, `gentle-ai sync --dry-run` previews the selected targets; `gentle-ai sync` refreshes their primary remote-authorization guidance. To select a specific managed client, use e.g. `gentle-ai sync --agent opencode`. This behavioral section is delivered with unconditional routing guidance, without requiring persona or `--include-permissions`. It requires explicit destination, operation, and credential/session authorization before remote work or ambient access discovery/reuse.

This update covers the 16 non-Pi primary instruction carriers only. Executor roles and Pi's package-owned instructions require separate behavioral coverage. Existing automation modes and remembered approvals may suppress runtime prompts. The guidance is not a sandbox or a fresh-human-per-execution guarantee. Shared settings merging and historical profile cleanup (compatibility for existing user configurations) preserve existing permission-rule order.

For OpenCode native remote-command asks, opt in separately: `gentle-ai sync --agent opencode --include-permissions` (or `--agent kilocode` for the shared generated configuration). Defaults ask for direct `ssh`, `scp`, `sftp`, and `rsync`, bare or with arguments; local-only rsync also asks conservatively. Existing restrictions and explicit custom allows remain authoritative, so custom configurations may still allow remote commands. Defaults do not rewrite those personal allows. Agent overrides and remembered approvals may also bypass a prompt.

Matcher fixtures follow OpenCode [v1.2.27 wildcard matching](https://github.com/anomalyco/opencode/blob/v1.2.27/packages/opencode/src/util/wildcard.ts) and its last-matching permission evaluation. They do not prove interception of absolute executable paths, env wrappers, interpreters, or arbitrary compound shell syntax; the runtime extracts command nodes separately. Kilocode runtime equivalence is not verified. Issue #4324 remains open for all-client/all-role completion.

For OpenClaw, sync reads the active workspace from `~/.openclaw/openclaw.json` (`agents.defaults.workspace`). It writes `AGENTS.md` / `SOUL.md` into that workspace, while MCP servers stay in the global OpenClaw config under `mcp.servers`.

For Hermes, gentle-ai is detect-only: it cannot install Hermes. Install Hermes manually first. Detection is driven by the Hermes home directory (the binary being on `PATH` is reported separately), resolved the same way Hermes resolves it: `HERMES_HOME` when set, otherwise `%LOCALAPPDATA%\hermes` on native Windows and `~/.hermes` on Linux and macOS. Once Hermes is detected, `gentle-ai install --agent hermes` injects context7 and Engram™ MCP blocks into `config.yaml`, writes ODD guidance and persona into `SOUL.md`, and copies skills to `skills/`, all inside that home. Install, sync, doctor, verification and uninstall use the same resolved directory. Use `gentle-ai sync --agent hermes` to update the managed configuration after upgrades.

### uninstall

Remove only the `gentle-ai` managed configuration from one or more agents. This does not uninstall external packages or binaries — it removes managed prompt sections, MCP entries, skills/config fragments, and other managed files, then updates `state.json` accordingly.

Before any change is applied, `gentle-ai` creates a backup snapshot of the affected files.

```bash
# Partial uninstall for specific agents
gentle-ai uninstall \
  --agent claude-code \
  --agent opencode

# Partial uninstall for specific components only
gentle-ai uninstall \
  --agent claude-code \
  --component persona,context7

# Complete uninstall of managed config from all supported agents
gentle-ai uninstall --all

# Skip confirmation prompt
gentle-ai uninstall --agent cursor --component skills --yes
```

Skills that install and sync keep as yours stay in place and are reported; see [Your own skills under the same name](components.md#your-own-skills-under-the-same-name).

If no `--component` flag is provided for a partial uninstall, `gentle-ai` removes all managed uninstallable components for the selected agent set.

An uninstall that removes every component of an agent (`--all`, or no `--component` flag) also retires what releases before v4.0.0 installed for the retired SDD workflow, with the same ownership proof as install and sync (see [Components](components.md)): `sdd-*` skills, commands, native agents, Codex profiles, the Kimi module, OpenCode and Kilocode agent entries and prompts, the Claude Code preflight hook, and the `<!-- gentle-ai:sdd-orchestrator -->` block of the agent's prompt files, including its active prompt, since uninstall delivers no routing guidance that would migrate it. Files whose bytes no release wrote are kept and reported: move or delete them yourself. A directory that is a symlink is never entered, Pi files are never touched, and everything uninstall changes is in its backup snapshot.

It also removes the `<!-- gentle-ai:codegraph-guidance -->` block that CodeGraph setup writes into the agent's prompt file, keeping your own text and its line endings. The block stays while another installed agent reads the same prompt file, and component-only uninstall always keeps it. If its markers do not enclose exactly what a release wrote, for example because you edited the block or quote the markers in your own text, uninstall leaves the block and tells you. As with the other sections, a prompt file left with only blank lines is deleted.

A complete Claude Code or Codex uninstall retires its global orchestrator modules. Both keep module files Gentle AI does not own; component-only uninstall preserves the module layout. See [Claude Code orchestrator modules](rollback.md#claude-code-orchestrator-modules) and [Codex orchestrator modules](rollback.md#codex-orchestrator-modules).

### update / upgrade

Check for and install new versions of `gentle-ai` itself. The pre-upgrade backup snapshot covers only the agents recorded in `state.InstalledAgents` (`~/.gentle-ai/state.json`) — not every agent config directory that exists on your machine.

```bash
# Check if a newer version is available
gentle-ai update

# Upgrade to the latest release (downloads new binary, replaces current)
gentle-ai upgrade
```

A failed check for one tool does not block results or upgrades for the other managed tools. Both commands show failed checks as `[!!]` and keep the partial-check warning visible; `upgrade` only attempts tools with a confirmed available update. When `update` shows an unknown version as `[??]`, the summary says the update state could not be determined instead of claiming everything is up to date. On beta, an unresolved installed release tag shows the same pinned manual install command in `update` and `upgrade`. If `main` is behind the resolved release, has diverged, or cannot be verified to advance it, neither command recommends replacing the installed binary.

Partial checks return exit code `0` when the remaining work succeeds. If every tool check fails, or an attempted upgrade fails, the command returns a non-zero exit code. `upgrade --dry-run` follows the same check policy without executing upgrades.

After any upgrade or manual binary replacement, run `gentle-ai sync` to refresh all managed assets to the new version's content.

If GitHub rate-limits update checks, export `GITHUB_TOKEN` or `GH_TOKEN` before running `gentle-ai update`/`upgrade`.

If Homebrew refuses an upgrade from an untrusted tap, trust only the artifact Homebrew names and retry the upgrade:

```bash
# Formula tools, for example gentle-ai
brew trust --formula gentleman-programming/tap/gentle-ai
brew upgrade gentle-ai

# Engram is a formula too
brew trust --formula gentleman-programming/tap/engram
brew upgrade engram
```

If you choose to install several tools from this tap, run `brew trust gentleman-programming/tap` instead. This broader option trusts all current and future formulas, casks, and external commands published in the tap.

**Self-update prompt behavior:**

| Situation | Behavior |
|-----------|----------|
| Interactive terminal (TTY) | Always prompts `Apply now? [Y/n]`. Empty Enter accepts. |
| Non-TTY (CI, pipe, script) | Auto-declines — never hangs. |
| `GENTLE_AI_YES=1` | Auto-accepts without prompting (for scripted upgrades). This variable is inherited by subprocesses, so scope it to a single invocation when needed (e.g. `GENTLE_AI_YES=1 gentle-ai …`). |
| `GENTLE_AI_NO_SELF_UPDATE=1` | Skips the self-update check entirely. |

`GENTLE_AI_CONFIRM_UPDATE` was removed. It is now ignored if set.

`GENTLE_AI_SELF_UPDATE_DONE` is an internal loop guard and should not be set manually.

### model assignment

The TUI **Configure Models** screen lets you assign models to supported agents, including Judgment Day roles (`jd-judge-a`, `jd-judge-b`, `jd-fix-agent`). Configure the available slots for your selected agent.

For Claude Code, the Custom picker offers `default`, `low`, `medium`, `high`, `xhigh`, and `max` for Sonnet, Opus, and Fable. An explicit effort is passed to the in-process reviewer with `--effort` and written to generated agent frontmatter; `default` inherits the runtime default. Haiku offers only `default`.

For Codex, efforts and speed come from the installed runtime (`codex debug models`):

- **Effort.** The Custom picker offers only the reasoning efforts each model advertises. `max` and `ultra` appear only on models that list them. Without discovery, the picker falls back to `low`–`xhigh`.
- **Speed.** After you choose a preset, the picker asks for speed only when the runtime advertises a service tier for that preset's orchestrator model. Fast is a service tier, not a reasoning effort. Gentle AI writes it once as the top-level `service_tier` in the Codex `config.toml` (under a valid `CODEX_HOME` for the real user home, or `<home>/.codex` for an isolated home or an unset/empty override), and Codex workers inherit that setting.
- **Standard.** Choosing Standard removes only the `service_tier` value Gentle AI wrote, and only while the config still holds that exact value. A `service_tier` you set yourself is never changed.

For Antigravity, you choose the agy model tier of each Judgment Day agent: `inherit` (the session model, agy's default), `flash_lite`, `flash`, or `pro`. The picker appears in the installer whenever Antigravity is selected, and later under **Configure Models → Configure Antigravity models**. Presets: **inherit**, **performance** (`pro` for every role), **economy** (`flash` judges, `flash_lite` fix agent), and **custom**. Gentle AI writes the tier to the `model:` frontmatter of `~/.gemini/config/agents/jd-*.md` and stores it in `state.json`, so `gentle-ai sync` keeps it. An unknown or missing tier renders `inherit`. agy has no per-agent effort setting, and ODD delegation keeps the session model.

### Codex configuration root

For the real user home, a non-empty `CODEX_HOME` must point to an existing directory. Relative values resolve against the process working directory. Codex mutations reject invalid overrides instead of creating them. Isolated or sandbox homes ignore the ambient override and keep their own `<home>/.codex` configuration.

Keep the same `CODEX_HOME` when installing, syncing, and uninstalling. Changing it selects a different root; it does not migrate managed files or remove assets from the previous root. Those old assets can remain orphaned. To remove them through uninstall, select the previous root again and verify it before running the uninstall; do not assume an uninstall under the new value cleans both roots.

### doctor

Read-only ecosystem health diagnostics — no changes made to your configuration:

```bash
gentle-ai doctor
```

Checks performed:

| Check | What it verifies |
|-------|-----------------|
| Tool binaries | Required tools present on `PATH` and successfully run a non-interactive version probe within five seconds (`--version`, or `version` for Engram); probe failures warn instead of reporting a healthy tool. Probe process trees are terminated before the check returns, including on timeout or cancellation. Shadow detection (wrong binary resolves first). The managed OpenCode launcher and the executable it delegates to count as one installation when the launcher comes first on `PATH`; when the target comes first, doctor warns that it bypasses the launcher |
| `state.json` validity | Parses `~/.gentle-ai/state.json`, reports schema/corruption issues, and checks installed agents' managed config directories using the same adapters as install/sync. Missing directories suggest sync; unrecognized agent IDs warn and require state inspection. Detection-only agents such as Conductor do not require their own config directory. |
| Installed asset version | Compares the recorded installation version with the running binary; on a mismatch, recommends `sync` using that binary's absolute path and flags a different copy resolved through `PATH` |
| OpenCode activation (`opencode:managed_profile`) | With OpenCode background subagents on (POSIX): a new login shell resolves `opencode` to the managed launcher, not to a copy that a later startup file puts first on `PATH`; warns when this cannot be verified |
| Engram MCP reachability | Confirms the Engram MCP server responds |
| Disk space | Warns when available space is critically low |

Each check reports **pass**, **warn**, or **fail** with an optional remedy hint. Run `doctor` first when troubleshooting an unexpected install or sync result.

For an asset-version warning, use the exact executable path printed by `doctor`, not a bare `gentle-ai sync` that could select another installation. Paths requiring quoting use POSIX single quotes or Windows cmd.exe double quotes; in PowerShell, prefix a quoted executable with `&`. If the invoked absolute path cannot be determined, `doctor` asks you to supply that path rather than suggesting a potentially different build. Sync refreshes assets for the selected build; it does not make different builds' asset versions agree.

### version

```bash
gentle-ai version
gentle-ai --version
gentle-ai -v
```

### Other commands

| Command | Purpose | Docs |
|---------|---------|------|
| `restore [--list \| latest \| <id>] [--yes]` | Restore managed config from a backup snapshot | [Rollback](rollback.md) |
| `telemetry` | Manage telemetry consent (`status`, `enable`, `disable`) and runtime events | [Telemetry](telemetry.md) |
| `review` | Receipt-Driven Development review lifecycle, including `review assess` and `review mode` | [Review Integration](review-integration.md) |
| `codegraph init --cwd <project-root>` | Validate a project root, initialize its CodeGraph index (used by generated agent guidance), and add `.codegraph/` to the worktree's local Git exclude file | [Components](components.md) |
| `codegraph [--help\|-h]`, `codegraph init [--help\|-h]` | Show local CodeGraph initialization help and exit successfully without initializing an index; other CodeGraph commands are not forwarded | |
| `skill-registry list [--json]` | List the resolved, deduplicated skill set | [Skill Registry](skill-registry.md) |
| `uninstall opencode-plugin <id> [--yes]` | Remove `gentle-logo` or a legacy external plugin registration (`sub-agent-statusline`, `sdd-engram-plugin`) left by older installations | — |

---

## CLI Flags (install)

| Flag                          | Description                                                                                                       |
| ----------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `--agent`, `--agents`         | Agents to configure (comma-separated). [IDs](agents.md)                                                           |
| `--component`, `--components` | Components to install (comma-separated). [IDs](components.md)                                                     |
| `--skill`, `--skills`         | Skills to install (comma-separated)                                                                               |
| `--persona`                   | Persona mode: `gentleman`, `neutral`, `custom` (`custom` keeps your existing persona unmanaged)                   |
| `--preset`                    | Preset: `full-gentleman`, `ecosystem-only`, `minimal`, `custom` (`custom` means manual component/skill selection) |
| `--scope`                     | Install scope for agent-scoped files: `global` (default, writes to each selected agent's global config directory) or `workspace` (writes to the current project root). Also settable via `GENTLE_AI_INSTALL_SCOPE` env var for CI/non-interactive use. |
| `--channel`                   | Release channel: `stable` (default), `beta`, or `nightly` (alias for `beta`). Also settable via `GENTLE_AI_CHANNEL`. |
| `--opencode-background-subagents` | OpenCode background subagents: `auto`, `on`, or `off`. Also settable via `GENTLE_AI_OPENCODE_BACKGROUND_SUBAGENTS`. See [below](#background-subagent-flags). |
| `--pi-background-subagents`   | Pi background-subagent policy projected for `gentle-pi`: `auto`, `on`, or `off` (on by default). Also settable via `GENTLE_AI_PI_BACKGROUND_SUBAGENTS`. See [below](#background-subagent-flags). |
| `--pi-exclude-package`        | Managed Pi package sources to skip during the `pi` install (comma-separated, repeatable), for example `npm:gentle-pi`. Allowed: `npm:gentle-pi`, `npm:pi-web-access`, `npm:pi-btw`; `npm:gentle-engram` cannot be excluded. Requires the `pi` agent. Also settable via `GENTLE_AI_PI_EXCLUDE_PACKAGES`; not saved in state, and an already-installed package is not removed. |
| `--claude-orchestrator-modules` | No effect, kept for existing scripts: global Claude Code already loads the review lifecycle on demand from `~/.claude/gentle-ai/orchestrator/` by default. Rejected with `--scope workspace` or without `claude-code` in the selection. Sync, uninstall and restore limits: [Claude Code orchestrator modules](rollback.md#claude-code-orchestrator-modules). |
| `--no-telemetry`              | Turn anonymous telemetry off before anything is installed; same as `gentle-ai telemetry disable`. With `--dry-run` nothing is saved. See [Privacy](privacy.md). |
| `--dry-run`                   | Preview the install plan without applying changes                                                                 |
| `--force-community-tools`     | Force community tools (currently CodeGraph) to reinstall at `@latest` and re-run the reconcile, even when the installed CLI is current. Nothing is uninstalled first. Requires CodeGraph in the selection. |

### Isolated installs

A caller that keeps everything in its own folder, such as a bundled Gentle Shell running `gentle-ai install --agent pi --scope global`, sets these variables. Each one must be an absolute path; an invalid value stops the command before detection or any write, with an error that names the variable. When none is set, nothing changes.

| Variable | What moves | Path rule |
| --- | --- | --- |
| `GENTLE_AI_HOME` | Gentle AI's own state | Replaces `~/.gentle-ai`: `state.json` (and its lock), `managed-assets.manifest.json`, `managed-assets.journal`, `telemetry.json` (and its lock), `backups/`, and `pi-codegraph.json` or `pi-codegraph-<hash>.json`. Install, sync, restore and backup deletion all use it. |
| `GENTLE_AI_PI_CONFIG_DIR` | gentle-pi's global config folder | The folder itself, the same one gentle-pi reads as `GENTLE_PI_CONFIG_HOME` (default `~/.pi/gentle-ai`). A global install or sync writes `<dir>/persona.json` and `<dir>/background-subagents.json` (with gentle-pi's `background-subagents-default-on.json` marker next to it). It wins over `GENTLE_PI_CONFIG_HOME`, which keeps its current meaning here (`<GENTLE_PI_CONFIG_HOME>/gentle-ai/background-subagents.json`). Workspace installs still write `<workspace>/.pi/gentle-ai/persona.json`. |
| `GENTLE_AI_ENGRAM_BIN` | The Engram binary | An existing executable file. Install runs `<file> version` before writing anything, then uses that file for `engram setup` and agent configuration: no `brew`, no download, no `go install`, no PATH or registry change. While it is set, dependency detection runs no `git`, `curl`, `node`, `npm`, `brew` or `go` command and no `npm config get prefix`, because those probes only feed warnings and Engram acquisition. |

Engram's memory data (`~/.engram`) is not moved. Combine these with `GENTLE_AI_NO_SELF_UPDATE=1` so the caller's pinned binary is not replaced.

## CLI Flags (sync)

| Flag                     | Description                                                                                          |
| ------------------------ | ---------------------------------------------------------------------------------------------------- |
| `--agent`, `--agents`    | Agents to sync (defaults to all installed agents)                                                    |
| `--skill`, `--skills`    | Skills to sync (comma-separated; defaults to selected preset skills)                                  |
| `--include-permissions`  | Include permissions sync (opt-in)                                                                    |
| `--include-theme`        | Include theme sync (opt-in)                                                                          |
| `--scope`                | `global` (default) or `workspace`; `workspace` refreshes only workspace-scoped files. Also settable via `GENTLE_AI_INSTALL_SCOPE`. |
| `--opencode-background-subagents` | Same as install: `auto`, `on`, or `off`                                                     |
| `--pi-background-subagents` | Same as install: `auto`, `on`, or `off`                                                           |
| `--dry-run`              | Preview the sync plan without applying changes                                                       |

`--strict-tdd` was retired in v4.0.0: ODD uses applicable test-first development by default, and sync rejects the flag.

### Background-subagent flags

For both flags, the first value set wins: the CLI flag, then a non-empty env var, then the previously saved `on`/`off` choice, then `auto`. `auto` reuses a saved choice and never writes a policy by itself. Only an explicit `on` or `off` is saved for later runs.

When nothing is saved, a non-interactive run resolves `auto` differently per agent:

- OpenCode: `off`.
- Pi: `on`, which is gentle-pi's own default, so no policy file is written. The interactive installer recommends `on`.

Pi background subagents are on by default. A Pi `off` saved by an earlier version, when they were opt-in, is switched to `on` once, on the first install or global sync of this version that includes Pi, and saved as `on`. Runs without Pi do not switch it; an explicit `on` or `off` is still saved by any run. An `off` you choose after that, with the flag, the env var, or the installer prompt, is kept and never switched again; an explicit `off` in that same first run also wins. If gentle-pi already has its `background-subagents-default-on.json` marker in its config folder, gentle-pi has already switched once, so Gentle AI adopts gentle-pi's current policy instead: `on` if gentle-pi's `background-subagents.json` says `on`, otherwise the saved `off` is kept. Either result is saved. Whenever Gentle AI writes `background-subagents.json` for gentle-pi, it also writes gentle-pi's `background-subagents-default-on.json` marker if missing, so gentle-pi does not switch that policy either.

For OpenCode background execution, see [Native OpenCode background subagents](opencode-profiles.md).

## CLI Flags (uninstall)

| Flag                          | Description                                                             |
| ----------------------------- | ----------------------------------------------------------------------- |
| `--agent`, `--agents`         | Agents to uninstall managed config from (required unless using `--all`) |
| `--component`, `--components` | Managed components to remove only from the selected agents              |
| `--all`                       | Remove managed configuration from all supported agents                  |
| `--yes`, `-y`                 | Skip the confirmation prompt                                            |

---

## Typical Workflow

```bash
# First time: install everything
brew install gentleman-programming/tap/gentle-ai
gentle-ai install --agent claude-code,cursor --preset full-gentleman

# After a new release: upgrade + sync
brew upgrade gentle-ai
gentle-ai sync

# Remove only managed persona config from one agent
gentle-ai uninstall --agent claude-code --component persona

# Adding a new agent later
gentle-ai install --agent windsurf --preset full-gentleman
```

### Homebrew upgrade troubleshooting

Homebrew 6 can require explicit trust for non-official taps and, on Linux, can
sandbox builds with Bubblewrap. `gentle-ai upgrade` and `scripts/install.sh`
auto-trust only the Gentle AI formula. For the broader tap-wide trust option,
see the [update and upgrade guidance](#update--upgrade). Manual upgrades may
still need this one-time command:

```bash
brew trust --formula gentleman-programming/tap/gentle-ai
brew upgrade gentle-ai
```

On Linux, if Homebrew reports that Bubblewrap cannot create a rootless sandbox,
there is nothing for Gentle AI to install: Bubblewrap is already present, but the
host blocks the rootless namespace primitives it needs. This is a security
tradeoff and should be an explicit admin decision. If your policy allows it,
fix the host namespace policy first:

```bash
sudo sysctl -w kernel.unprivileged_userns_clone=1
sudo sysctl -w user.max_user_namespaces=28633
sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0 || true
```

Use `HOMEBREW_NO_SANDBOX_LINUX=1 brew upgrade gentle-ai` only as a final
workaround when your distro policy forbids the namespace settings; it disables
Homebrew's Linux sandbox for that command.


---

## Dependency Management

`gentle-ai` auto-detects prerequisites before installation and provides platform-specific guidance:

- **Detected tools**: git, curl, node, npm, brew, go
- **Version checks**: validates minimum versions where applicable
- **Platform-aware hints**: suggests `brew install`, `apt install`, `pacman -S`, `dnf install`, or `winget install` depending on your OS
- **Node LTS alignment**: on apt/dnf systems, Node.js hints use NodeSource LTS bootstrap before package install
- **Dependency-first approach**: detects what's installed, calculates what's needed, shows the full dependency tree before installing anything, then verifies each dependency after installation
