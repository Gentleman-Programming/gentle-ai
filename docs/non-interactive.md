# Non-Interactive Mode

> [!NOTE]
> These docs track `main`, which may include unreleased changes. For the latest release, see the [v4.0.0 docs](https://github.com/Gentleman-Programming/gentle-ai/tree/v4.0.0/docs).

Use non-interactive mode for CI, scripts, or reproducible local setup.

## Command

```bash
go run ./cmd/gentle-ai install [flags]
```

## Supported flags

- `--agent`, `--agents`: comma-separated and repeatable.
- `--component`, `--components`: comma-separated and repeatable.
- `--skill`, `--skills`: comma-separated and repeatable.
- `--persona`: explicit persona id.
- `--preset`: explicit preset id.
- `--scope`: `global` (default, writes to each selected agent's global config directory) or `workspace` (writes agent-scoped files to the current project root `./`).
- `--channel`: `stable` (default), `beta`, or `nightly` (alias for `beta`).
- `--opencode-background-subagents`, `--pi-background-subagents`: `auto`, `on`, or `off`. Without a flag, env var, or saved choice, OpenCode's `auto` resolves to `off` in non-interactive runs, while Pi's resolves to `on` (gentle-pi's own default) without writing a policy file. A Pi `off` saved before background subagents became on by default is switched to `on` once, by the first install or global sync that includes Pi, unless gentle-pi already recorded its own default-on marker, in which case gentle-pi's current policy is adopted; an `off` you choose after that is kept.
- `--pi-exclude-package`: comma-separated and repeatable managed Pi package sources to skip during the `pi` install, such as `npm:gentle-pi`. Requires the `pi` agent; `npm:gentle-engram` cannot be excluded. Install only.
- `--dry-run`: render plan without executing.

`gentle-ai sync` accepts the same `--scope` and background-subagent flags and env vars. See [Usage](usage.md#cli-flags-sync).

## Environment variables

| Variable | Values | Description |
|----------|--------|-------------|
| `GENTLE_AI_INSTALL_SCOPE` | `global` \| `workspace` | Sets the install scope without a flag. Useful in CI. Equivalent to `--scope`. Default: `global`. |
| `GENTLE_AI_CHANNEL` | `stable` \| `beta` \| `nightly` | Equivalent to `--channel`. Default: `stable`. |
| `GENTLE_AI_OPENCODE_BACKGROUND_SUBAGENTS` | `auto` \| `on` \| `off` | Equivalent to `--opencode-background-subagents`; the flag wins when both are set. |
| `GENTLE_AI_PI_BACKGROUND_SUBAGENTS` | `auto` \| `on` \| `off` | Equivalent to `--pi-background-subagents`; the flag wins when both are set. |
| `GENTLE_AI_PI_EXCLUDE_PACKAGES` | comma-separated Pi package sources | Equivalent to `--pi-exclude-package`; a non-empty flag wins, and an empty value counts as unset. Not saved in state. |

`workspace` scope is not Claude-only: it applies to the selected agents' agent-scoped files such as system prompts, skills, agent guidance, and persona files. Global-only integrations, like package installs or agent settings that must live in the tool's global config, remain global.

## Platform behavior

The installer detects the platform automatically at runtime — there is no flag to override platform selection. The detected platform profile determines which package manager is used for install commands:

| Platform | Package manager | Example install command |
|---|---|---|
| macOS | `brew` | `brew install anomalyco/tap/opencode` |
| Ubuntu/Debian | `apt` | `sudo npm install -g opencode-ai` |
| Arch | `pacman` | `sudo npm install -g opencode-ai` |
| Fedora/RHEL family | `dnf` | `sudo npm install -g opencode-ai` |

The `--dry-run` output includes a `Platform decision` line showing `os`, `distro`, `package-manager`, and `status`.

## Examples

macOS (or any supported platform — same flags, platform is auto-detected):

```bash
go run ./cmd/gentle-ai install \
  --agent claude-code,opencode \
  --component engram,skills \
  --skill go-testing \
  --persona gentleman \
  --preset full-gentleman \
  --dry-run
```

The flags are identical across platforms. Only the resolved install commands change based on detection.

## Error handling

- Unknown or unsupported options fail fast with validation errors.
- Running on an unsupported platform exits immediately before any install work begins.
