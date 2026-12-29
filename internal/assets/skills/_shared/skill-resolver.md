# Skill Resolver — Universal Protocol

Any agent that **delegates work to sub-agents** MUST use this protocol to resolve relevant skills and pass them safely.

## Why This Exists

Sub-agents start with no project skill context. The registry gives delegators a cheap index of available skills without rewriting or summarizing those skills.

## When to Apply

Before every sub-agent launch that involves reading, writing, reviewing, testing, documenting, or creating project artifacts. Skip only for purely mechanical commands.

## The Protocol

### Step 1: Obtain the Skill Registry

The registry is an **index** of skill names, triggers, scopes, and exact `SKILL.md` paths. It is not a compact-rules bundle.

Resolution order:

1. In Pi, use the current effective session view, which combines disk entries with that session's runtime-resolved skills. The shared file alone omits session-only entries.
2. For other delegators, read the current `.atl/skill-registry.md` disk index. Do not substitute a stale Engram or session copy.
3. No effective view or disk index found → proceed without project skills and warn the user to run `gentle-ai skill-registry refresh`.

### Step 2: Match Relevant Skills

Match on two dimensions:

| Context | Match against |
| --- | --- |
| Code/files | Registry trigger/description mentions the language, framework, tool, or path context |
| Task/action | Registry trigger/description mentions actions like PR, review, docs, tests, Jira, comments, release |

Prefer the smallest useful set. If more than five skills match, keep the five most relevant and prioritize code context over task context.

### Step 3: Pass Skill Paths

Inject paths, not summaries:

```markdown
## Skills to load before work

Read these exact files before reading, writing, reviewing, testing, or creating artifacts:

- /absolute/path/to/skills/go-testing/SKILL.md
- /absolute/path/to/skills/typescript/SKILL.md
```

The sub-agent MUST read those files before task-specific work. `SKILL.md` is the runtime contract and source of truth.

### Step 4: Report Resolution

Sub-agents MUST report `skill_resolution`, except Judgment Day judges, whose result JSON forbids it:

- `paths-injected` — received exact skill paths from the delegator and loaded them.
- `paths-invalid` — received skill paths from the delegator, but at least one could not be loaded.
- `fallback-registry` — no paths received, self-loaded paths from the registry.
- `fallback-path` — loaded an explicit fallback path outside the registry.
- `none` — no skills loaded.

If a sub-agent reports anything other than `paths-injected`, the orchestrator MUST re-read the registry before the next delegation.

## Compaction Safety

- The shared disk index persists in `.atl/skill-registry.md`; Pi's effective view is session-local and must not be written to the file or Engram.
- After compaction, select paths again from the current effective view or disk index.
- Sub-agents receive exact files to read, so skill meaning is not degraded by generated summaries.

## Integration Points

- **ODD Orchestrator**: resolves paths for bounded exploration, implementation and verification delegations.
- **judgment-day**: resolves paths before Judge A, Judge B, and Fix Agent.
- **Other delegators**: use this protocol when launching sub-agents.
