# Privacy

Gentle AI sends anonymous usage telemetry **by default**. Telemetry never includes your code, prompts, diffs, file paths, repository names, or hostnames, and does not collect usernames. One exception: names you choose yourself for a model provider, or for a model that starts with a public family name such as `gpt-yourname`, can be sent as written. To turn telemetry off, run:

```bash
gentle-ai telemetry disable
```

## Telemetry

| Data | What it contains |
| --- | --- |
| Install and heartbeat events | A random install ID, Gentle AI version, operating system, architecture, installed agents and components, whether receipt-driven development is enabled, and sync and review counters |
| Runtime usage from Pi, OpenCode, Claude Code, and Codex | Model, effort, agent class, token counts, timing, and error category. No install ID |

- **Before anything is sent:** the first `install`, `update`, or `sync` that completes, or an explicit `gentle-ai telemetry trigger`, prints a notice and sends no install or heartbeat event. Those can be sent from the next run on, and runtime usage from your next agent activity, unless you opt out first.
- **During installation:** the installer shows this setting and a link to this policy where you confirm; press `t` to turn telemetry off, or run `gentle-ai install --no-telemetry`.
- **Other ways to opt out:** set `DO_NOT_TRACK=1` or `GENTLE_AI_TELEMETRY=0`. Telemetry is also off when `CI` or `GITHUB_ACTIONS` is set to anything other than empty, `0`, or `false`.
- **See it first:** `gentle-ai telemetry preview` prints the next install or heartbeat event without sending it.
- **Where it goes:** `telemetry.gentlemanprogramming.com`, a collector run by the project. It never writes your IP address to its database or logs; it only holds it in memory for a short time to limit abuse.
- **How long it is kept:** raw events are kept for 90 days, then deleted or aggregated.
- **Separate Gentle Shell:** one installed with its own private home starts with your opt-out.

[Telemetry](telemetry.md) documents every field and rule.

## Updates and downloads

Gentle AI contacts GitHub to check for new versions and project notices. If it finds a GitHub token in `GITHUB_TOKEN`, `GH_TOKEN`, or the `gh` CLI, it sends that token to the GitHub API to authenticate version checks. Set `GENTLE_AI_NO_SELF_UPDATE=1` to skip the self-update check at startup; it does not turn off the other requests in this section.

Installing or updating components downloads them from their publishers, such as GitHub, the npm registry, and the Go module proxy. Those services receive your IP address, as with any web request, and apply their own privacy policies.

## Tools you connect

Gentle AI configures AI agents and optional components that you choose. Once configured, they connect to their own services: your agent sends prompts and code to its model provider, and Context7 receives documentation queries. Their privacy policies apply. [Engram](https://github.com/Gentleman-Programming/engram) stores memories locally by default.
