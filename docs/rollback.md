# Backup & Rollback Guide

> [!NOTE]
> These docs track `main`, which may include unreleased changes. For what has shipped, see the [latest release](https://github.com/Gentleman-Programming/gentle-ai/releases/latest).

The backup system automatically snapshots your configuration files before every install, sync, and upgrade. Backups are compressed, deduplicated, and automatically pruned to keep disk usage under control.

## How it works

Every time you run `gentle-ai install`, `sync`, or `upgrade`, the system:

1. **Computes a checksum** of all files that will be backed up
2. **Skips the backup** if it would be identical to the most recent one (dedup)
3. **Creates a compressed snapshot** (`snapshot.tar.gz`) with all your config files
4. **Prunes old backups** — keeps the 5 most recent, deletes the rest

## Snapshot contents

- `manifest.json` — metadata (source, timestamp, file count, checksum, pin status)
- `snapshot.tar.gz` — compressed archive of all backed-up files
- For paths that did not exist before the operation, the manifest tracks `existed=false`

> **Backup scope**: pre-upgrade and pre-sync snapshots cover only the agents listed in `state.InstalledAgents` (`~/.gentle-ai/state.json`). Config directories for agents you installed outside of gentle-ai are not included in the snapshot.

Legacy (pre-v1.16) backups use a `files/` directory with plain copies instead of a tar.gz archive. Both formats are fully supported for restore.

## Retention policy

| Setting | Default | Behavior |
|---------|---------|----------|
| Keep count | 5 | The 5 most recent unpinned backups are kept |
| Pinned backups | Never deleted | Survive pruning regardless of count |
| Duplicates | Skipped | If config hasn't changed, no new backup is created |
| Compression | Always | New backups use tar.gz (~75% smaller) |

## Pinning backups

You can mark any backup as "pinned" in the TUI to protect it from automatic pruning:

1. Run `gentle-ai` and navigate to the **Backups** screen
2. Use `j`/`k` to select a backup
3. Press **`p`** to toggle pin/unpin
4. Pinned backups show a `[pinned]` indicator

Pinned backups are never automatically deleted, even when the retention limit is exceeded.

## Managing backups (TUI)

| Key | Action |
|-----|--------|
| `j` / `k` | Navigate up/down |
| `Enter` | Restore selected backup |
| `p` | Pin/unpin (protect from pruning) |
| `r` | Rename (add a description) |
| `d` | Delete |
| `Esc` | Back |

## Restore behavior

### Restore from the CLI

```bash
gentle-ai restore --list          # List available backups
gentle-ai restore latest          # Restore after interactive confirmation
gentle-ai restore <id> --yes      # Restore without prompting (-y also works)
```

Flags work before or after the backup target. `--list=true` and `--yes=true`
match the bare flags; `--list=false` disables listing, and `--yes=false` requires
confirmation. Repeated flags use the last value. With listing disabled, a target
(`latest` or `<id>`) is required; otherwise the command returns a usage error.
Invalid boolean values and unknown flags return an error without restoring.

`--` ends flag parsing: all following arguments are backup targets, not flags.
At most one target is accepted. For example, `restore -- latest` still requires
confirmation, while `restore latest -- --yes=true` returns a usage error without
restoring because it supplies two targets.

### Codex configuration outside the user home

For CLI restore of a backup written to an external `CODEX_HOME`, keep `CODEX_HOME` pointing to that same existing directory. CLI restore authorizes that validated directory and its current `CODEX_HOME` symlink spelling, not their parents; unrelated destinations and symlink escapes remain refused. Automatic install and sync rollback also authorize that `CODEX_HOME` directory when Codex is selected, because the run snapshotted Codex files there. TUI restore still uses its existing scope.

### Restored files

- If `existed=true`: restores the file from the snapshot to its original path
- If `existed=false`: removes the file (reverting files created during install)
- Each restored regular file is written atomically (temporary file, then rename), so its contents are never left half-written
- A symlinked configuration file is restored through its link when it still names the file the backup recorded; the link itself is kept. A link removed after the backup is put back if the file it named still exists; otherwise the entry is reported as an error. If the path was a regular file and became a link, or the link was pointed elsewhere or replaced by a regular file, the entry is refused, because that file was never backed up. If nothing existed at the path when the backup was made, a link created there later is removed like any other new file, and the file it names is kept
- A restore as a whole is not atomic: if one entry fails, the remaining entries are still restored and every failure is reported. A manifest entry whose path is outside the allowed roots ends the restore at that entry
- Works with both compressed (tar.gz) and legacy (plain file) backups

### Automatic rollback during install and sync

When an install or sync step fails, `gentle-ai` restores the snapshot it took before the run. That restore does not check what changed in between:

- an edit you make to a backed-up file while the command runs can be overwritten
- a file created during the run at a backed-up path that did not exist before can be removed

There is no locking or concurrency protection. Avoid editing agent configuration while install or sync runs.

In the installation TUI, completed rollback steps appear as `↶ <step> (rolled back)`,
not as pending steps. They count toward completed progress, so a finished pipeline
with a completed rollback reaches 100%. The original installation error remains
visible; press **Enter** to continue to the result screen.

## Claude Code orchestrator modules

User-global Claude Code install and sync keep the orchestrator in `~/.claude/CLAUDE.md`, always loaded, except the review lifecycle: that goes to an on-demand module, `~/.claude/gentle-ai/orchestrator/orchestrator-verification.md`, tracked by the ownership ledger `.gentle-ai-orchestrator-module-ownership.json` in that directory. Workspace Claude Code keeps the full text in one file. `--claude-orchestrator-modules`, the opt-in of earlier releases, is still accepted by install but changes nothing, `=false` included; it is still rejected with `--scope workspace` or a selection without Claude Code before anything is written.

| Operation | What happens |
|-----------|--------------|
| Install / sync, global scope | The first run moves an earlier full-text `CLAUDE.md` to the modular layout; later runs refresh the core, its module and the ledger. The writer and skills modules of earlier releases return to `CLAUDE.md`: an unmodified copy is removed, a modified one stays and is no longer used. Without a ledger, if something of yours is in the way (a file or link at `~/.claude/gentle-ai`, your own file at a module path, a directory there that cannot be written), it stays untouched, `CLAUDE.md` gets the full text and the run prints which path to move; the next sync tries again. The full text and the notice also apply when your home path has a backtick or a line break, which the core cannot quote. A `gentle-ai` or `orchestrator` directory that cannot be searched (mode 0000, for example) stops the run with an error instead. A file identical to the installed module does not count as in the way: it is treated as ours, so uninstall removes it. With a ledger, a run that writes a module or the ledger into a read-only `orchestrator` directory leaves it 0755, and a modified module the core references, or a malformed ledger, stops the run before any of these files changes; earlier steps of the same run may already have written other files, which automatic rollback restores. Workspace scope and other agents keep the monolith. |
| Uninstall, complete Claude Code removal | `CLAUDE.md` returns to the monolithic orchestrator first. Then only modules whose bytes match the ledger, and the ledger itself, are removed. Modified or unowned known files stay and are listed as manual actions. Unknown files stay without being enumerated. A component-only uninstall does not touch the modules. |
| Failed uninstall | Uninstall has no automatic rollback. If retirement fails after changing files, the CLI and TUI reports ask you to inspect `CLAUDE.md` and the module directory before rerunning, and Claude Code stays recorded as installed. |

### Snapshots and manual restore

Pre-upgrade Claude Code snapshots, and install, sync and complete-uninstall snapshots while the modules are in use, record nine fixed paths: `CLAUDE.md`, all seven known module filenames (delegation, verification, tracking, memory, writer, prompts, skills) and the ledger, including the ones that do not exist yet. This is the snapshot scope, not a list of installed or owned files: Gentle AI installs only the modules it needs, and the ledger owns only what it installed. The delegation module is no longer installed; an owned copy from an earlier release is retired on the next install or sync, and a modified one stays. The verification module holds the review lifecycle; after a downgrade, the older release's next install or sync puts that text back in the core and, if it already has the module layout (v4.1.0 or later for Claude Code, v4.5.0 or later for Codex), retires the module if it is unmodified. Earlier releases ignore the module files and the ledger and leave them on disk.

Restoring one of these snapshots with `gentle-ai restore` or the **Backups** screen puts each of the nine paths back as it was:

- **A path recorded as absent is deleted, even if you created or modified that file later and Gentle AI never owned it.**
- Other files in the module directory are kept.
- Snapshots taken before this layout existed do not record module or ledger paths. Of the nine paths, restoring them changes only `CLAUDE.md` (other files they recorded, such as settings, are restored as usual); module files and the ledger stay, and the next global sync returns to the modular layout.

## Codex orchestrator modules

User-global Codex install and sync use an always-loaded core in `~/.codex/AGENTS.md` plus reachable on-demand modules in `~/.codex/gentle-ai/orchestrator/`. The ownership ledger in that directory records only the module bytes Gentle AI installed. Workspace Codex stays monolithic in `<workspace>/.codex/AGENTS.md`.

Install, sync, and upgrade snapshots plan nine fixed paths before writing: `AGENTS.md`, all seven known module filenames, and the ledger. A failed install or sync restores that snapshot. Restore has the same concurrency limitation described above: a path recorded as absent is deleted even if it appeared while the operation was running.

A modified referenced module or malformed ledger rejects the module update without changing the Codex core or module data. The delegation module is no longer installed; an owned copy from an earlier release is retired on the next install or sync, and a modified one stays. A complete Codex uninstall publishes the monolithic core before removing ledger-owned modules and the ledger; modified or unowned modules remain for manual review. An install or sync that writes a module or the ledger into a read-only `orchestrator` directory leaves it 0755. Component-only uninstall preserves the modular layout.

## OpenCode review skill

User-global OpenCode install and sync keep the review entry rule in the `gentle-orchestrator` prompt of `~/.config/opencode/opencode.json` (or `.jsonc`) and the rest of the review contract in a native skill, `~/.config/opencode/skills/gentle-ai-review/SKILL.md`. A comment right under the frontmatter, `gentle-ai:managed-opencode-review-skill/v1`, marks it as ours: sync refreshes a file that has it there, your edits included, and brings back a deleted one. As with our other skills, a read-only file is refreshed too and a `skills` folder linked inside your home is followed. To keep your own version, remove that comment.

A file without the comment there, a directory or link in its place, or a read-only `gentle-ai-review` folder stays untouched. Nothing is written either when `skills` is a broken link or links outside your home, where a restore cannot reach. The prompt then keeps the full contract and the run prints why; the next sync tries again. Workspace scope, project settings and settings under `OPENCODE_CONFIG_DIR` always keep the full contract. An OpenCode permission that denies skills makes this one absent for the agent: the prompt tells it to run no review and ask for `gentle-ai sync`, which cannot fix that. Allow `gentle-ai-review` in your `permission.skill` rules instead.

If the whole OpenCode folder is outside your home, through a link or `XDG_CONFIG_HOME`, the skill goes there with your settings. A restore stops at those settings, as it did before this skill existed.

Install, sync, upgrade and uninstall snapshots include the skill. Snapshots from earlier releases do not: restoring one, or downgrading, brings the full contract back to the prompt and leaves the skill on disk. If your own file is there by then, a restore keeps it and says so. The restored prompt may still point at our skill, and then the agent runs no review until you run `gentle-ai sync`. A complete OpenCode uninstall removes the skill and its folder if it is empty, or says why it kept them; a component-only uninstall keeps both the skill and the prompt.

## If verification fails

1. Review failed checks in verification report
2. Restore from latest snapshot via the TUI or `gentle-ai restore latest`
3. Re-run install with `--dry-run` to validate plan
4. Re-run install after fixing external dependencies

### Recover a preserved native review agent

**Keeping the file is valid.** A “preserved, not updated” warning means Gentle AI cannot verify ownership: the ledger entry is missing or the file differs from its recorded hash. It does not prove that you customized the file. Even bytes matching the current template do not prove continuing consent to management; a ledger-less matching file remains unmanaged.

To opt back into management for one warned file:

1. Back up the **exact path printed in the warning** outside the agent directory. Open the backup and compare its bytes with the original before proceeding; retain any customizations.
2. Remove **only that warned file**, after verifying the backup. Do not delete the agent directory, other agents, or the ownership ledger. Do not hand-write ledger entries or hashes.
3. Rerun your existing `gentle-ai install` or `gentle-ai sync` invocation with the same runtime, scope, and model choices. For an already configured runtime, sync restores persisted model assignments. Use an explicit scope; for workspace scope, run from the original project directory. Retain any other flags you previously used.

Examples for already configured runtimes in **global** scope (choose only the runtime that owns the warned path):

| Runtime | Recovery command |
|---------|------------------|
| Claude Code | `gentle-ai sync --agent claude-code --scope global` |
| Kiro IDE | `gentle-ai sync --agent kiro-ide --scope global` |
| Kimi | `gentle-ai sync --agent kimi --scope global` |

For workspace installations, use `--scope workspace` instead, from the original project directory. If reinstalling rather than syncing, follow the [install examples](usage.md#install) and retain your original agent, component/preset, scope, and model choices; do not substitute a fresh preset blindly. Sync/install can refresh other managed assets in the selected runtime and scope, not just this file.

Afterward, confirm the file was regenerated and the warning for that path is gone on the next sync. A retired agent filename may no longer be generated; removing it does not bring back a retired template. Compare any customized backup with the new file before selectively reapplying changes. **Do not blindly overwrite the regenerated file with the backup**: modified bytes will again be preserved rather than updated. Keep the verified backup until recovery is confirmed.

## What rollback does NOT cover

- Packages installed via `brew install`, `apt-get install`, or `pacman -S` are not uninstalled during rollback. The snapshot system handles configuration files only.
- If you need to undo a package install, use your platform's package manager directly (e.g., `brew uninstall`, `sudo apt-get remove`, `sudo pacman -R`).
