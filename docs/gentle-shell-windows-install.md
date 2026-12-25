# Gentle Shell from the Windows installer TUI

**Implementation candidate, not yet qualified for Windows users.** This change
ports the existing Separate installer TUI to Windows 10 22H2 (build 19045) and
Windows 11 x64. Actual Windows
installation, both UI openings and terminal restoration remain unverified.
Cross-compilation is not a substitute for those checks.

## Candidate path

From a build of this feature, in a normal **non-Administrator** Windows terminal:

```powershell
gentle-ai shell install
```

Choose a private local NTFS destination, review its physical selection, and
confirm installation. After a successful installation, the owned bindings are
`TARGET\bin\gentle-shell.cmd` and `TARGET\bin\pi.cmd`. No personal PATH,
shell profile, existing Pi or personal configuration is overwritten.
These commands are candidate instructions, not a claim that stock native 4.0.0
already contains this unreleased installer.

## Updating while Gentle Shell is open

Run the installer from a separate terminal outside the installation folder.
If the update pauses, save your work, exit Gentle Shell normally and close
any listed programs using its files. Move other terminals out of the folder.
Press **Enter** to check again or **Esc** to cancel. The installer never
stops those processes for you.

If Gentle Shell was running, press **r** after a successful update to open
one new console using the updated installation, or **Enter** to finish
without reopening. This does not replay commands or restore individual
sessions. If reopening fails, try `TARGET\bin\gentle-shell.cmd` manually.

## Review boundaries

| Boundary | Implementation |
|---|---|
| Scope | Windows 10 22H2 (build 19045) and Windows 11 x64, Separate only; Server and ARM64 refused |
| gentle-ai TUI experience | Persona, Background subagents, Strict TDD, Global RDD, CodeGraph and Context7 are staged on Stable and on Main preview; Main preview selects the Main channel; "On my existing Pi" is shown disabled with the Separate-only reason; `selection.json` never retains the profile |
| Tooling | Private pinned Node 24.18.0 and Go 1.27.1 ZIPs |
| Composition | Stock Pi 1.0.0 and gentle-pi 4.0.0, complete SHA512 source lock, no implicit lifecycle scripts |
| Native | Explicit authenticated stock Go SumDB source-build API for native 4.0.0 |
| Ownership | Current SID, private DACLs, NTFS volume/file IDs, no reparse/drive aliases or selected hard links |
| Publication | Owned sibling stage, confirmation readback, no replace-existing rename |
| Processes | Suspended child bound before resume; Job Object CPU/memory/process readback against the [session limits](#session-limits), inherited console, bounded cleanup |
| Preservation | Isolated HOME/agent/config, caller CWD inherited; console modes saved/restored; personal PATH unchanged |

## Session limits

Each launch runs in a Job Object with an exact budget. The default is 4 CPUs, 8 GiB committed memory and 512 processes. When Windows reports that the job hit its memory or process limit, the launcher prints the limit, its value and the flag that raises it after the session ends. Builds, test suites or emulators started by the agent share that budget, so raise it when they are slow or fail for lack of memory:

```powershell
gentle-ai shell limits                                   # show the current budget
gentle-ai shell limits --cpus 6 --memory 12G --tasks 2048
gentle-ai shell limits --reset                           # back to the defaults
```

The setting is per user (`%USERPROFILE%\.gentle-ai\shell-limits.json`) and applies from the next launch. Flags left out keep their value. Values must be finite: 1 CPU up to the host count, 1G to 1T memory, 64 to 65536 processes. Sizes are rounded down to a whole MiB. The job limits committed memory, so there is no swap budget and `--swap` is refused. The CPU cap is the configured CPUs' share of the machine, at most all of it.

The launching process reads the setting and passes it to the worker. The job is created with these values, and the worker checks its own job against them exactly, so an edited or invalid setting refuses the launch instead of running unbounded.

## Downloads on slow or flaky networks

Supplier archives (Node, Go, fd, ripgrep, CodeGraph) have no whole-download deadline. A transfer fails only when it receives no data for 60 seconds, or after a 30-minute ceiling. Connection resets, timeouts, temporary DNS errors and HTTP 5xx or 429 responses are retried up to three attempts with backoff. Other HTTP errors and any size or SHA-256 mismatch fail at once. GitHub release redirects are accepted to any HTTPS host under `githubusercontent.com`; the pinned SHA-256 and size remain the integrity check.

Verified archives are cached in `%LOCALAPPDATA%\gentle-shell\cache\downloads`. A cache entry is written under a temporary name and renamed into place, so a crash cannot leave a partial entry. An owned entry that fails its size or SHA-256 check is deleted and downloaded again.

## Replaced-backup retention

A reconfigure that retires the installed tree renames it to a sibling
`TARGET.replaced-<UTC>` backup (for example
`C:\Users\...\gentle-shell.replaced-20260101T130000Z`) before publishing the
replacement. The Main snapshot is acquired before that rename, so a failed
Main download retires nothing. When any later step fails before the
replacement is published (a download, provisioning, or a changed selection),
the installer first stops its acquisitions and cleans the stage, then moves
the backup back to `TARGET` and reports `previous Windows installation
restored`. It never removes or overwrites a destination that exists: if one is
present, or the backup's physical identity changed, or the rename fails, both
trees are kept and the error names the path as `backup retained at ...`. A
failure after publication (verification or launchers) keeps the published
tree and the backup. After the new installation is published, verified and its
launchers are confirmed, the installer bounds those backups to **one recent
tree**: the backup it just created is always retained, and when the system
clock has drifted the lexically latest candidate is retained as well, so clock
skew never deletes the genuinely most recent tree. Every older candidate is
removed only through the same positive validation as a single removal
(canonical manifest, original active destination, current SID and physical
identity, rechecked immediately before deletion). Unrelated folders, wrong
markers and noncanonical timestamps are ignored; an invalid or uncertain
candidate is preserved whole and reported. Retention failure is a warning and
never retracts a valid installation.

In the TUI, **Manage → Replaced backups** lists every candidate with its size
(`≥` marks a lower bound when the bounded walk stopped early) and marks the
latest. Listing never validates or deletes anything. **Clean older backups**
asks for confirmation, then removes every candidate except the latest through
the same validated removal; uncertain trees are preserved and shown.

## Removed-backup retention

An uninstall renames the installed tree to a sibling `TARGET.removed-<UTC>`
backup and prunes it to the minimal retained set (config, agent, home,
selection and manifest). The same one-tree bound applies: after the uninstall
succeeds, the backup it just created is kept and every older `TARGET.removed-*`
backup is removed. A removed backup is deleted only when it is an exact
canonical sibling, a directory owned by the current account, carries a canonical
manifest and selection for the original destination, and every top-level entry
passes the owned-identity check, rechecked immediately before deletion. Replaced
backups are a separate family and are never touched by this step. An uncertain
older backup is preserved whole and reported; the uninstall itself is never
undone.

## Files in use

Renames and removals of installer-owned paths retry a
sharing, lock or access violation with a short bounded backoff (about 2.6 s in
total), which covers an antivirus scan or the search indexer briefly holding a
freshly written file. A path still busy after the last attempt reports the
original Windows error and asks you to close the program holding the file
(for example an antivirus scan or an open editor or terminal) and retry. A
CodeGraph archive that stays locked still fails the install, because the stage
is published as the installation and must not carry it. Preference files are
replaced atomically: the new content is written and read back as a sibling
first and then renamed over the previous file, so an interrupted replacement
keeps the previous file.

## Persistent memory (Engram)

Separate provisions Engram from the gentle-pi it installs, never from a
second version list. The `gentle-engram` companion joins the verified npm
composition at that gentle-pi's exact pin and is declared in the private
agent's `settings.json` exactly as bundled Gentle Shell declares it
(`npm:gentle-engram@<version>`). The SHA-256-pinned Engram core is published
to `AGENT\bin\engram.exe`. Memory is shared like the bundled install: a
launch reuses a verified Engram server on `127.0.0.1:7437`, or starts one on
your real `~/.engram` store, so every agent sees the same memory. If a piece
is missing or cannot be verified, the install still succeeds and Shell runs
without memory. On Windows both channels provision this stock composition
before any Main overlay, so Stable and Main preview installs both get Engram
memory. Windows installs are Separate only, so there is no Shared or
"On my existing Pi" variant to receive Engram.

### How each launch decides memory

A Separate installation shares your global Engram memory, the same way the bundled Gentle Shell and your other agents do. Each launch decides memory once, in the entry process before the owned Job Object starts, and never fails the launch because memory is unavailable:

- **Version and help runs never probe or start a server**: a launch with `--version`, `-v`, `--help` or `-h` runs with `ENGRAM_STARTUP_POLICY=disabled` and no notice, as in the bundled Gentle Shell.
- **You already chose Engram settings.** If your environment sets `ENGRAM_BIN`, `ENGRAM_URL`, `ENGRAM_DATA_DIR`, `ENGRAM_PORT`, `ENGRAM_SOCKET`, `ENGRAM_DATABASE_URL` or `ENGRAM_SERVER_MODE` (or an `ENGRAM_STARTUP_POLICY` other than `allow`), those exact values are passed to the session unchanged, nothing is probed or started, and memory runs disabled for that launch, as in the bundled Gentle Shell. An explicit `ENGRAM_BIN` or `ENGRAM_URL` is never replaced; without your own `ENGRAM_BIN`, the session gets the installation's verified core instead of any `engram` on `PATH`.
- **A verified server is running.** A server on `127.0.0.1:7437` whose `/compatibility` answer proves a startup-verified store is reused through `ENGRAM_URL=http://127.0.0.1:7437`.
- **Nothing is listening.** The installation's verified Engram core (`AGENT\bin\engram.exe`) starts `engram serve` detached in its own process group, outside the Job Object, with your real home, so the store is your usual `%USERPROFILE%\.engram`. This store is the only thing a Separate installation writes outside its own folder; the server keeps running after the session ends, like any shared Engram server.
- **Anything else disables memory for that launch.** A listener that does not prove compatibility, a store migrated by a newer Engram than the installation's core, a missing core, or a server that does not report ready within about 10 seconds starts nothing. The session starts with `ENGRAM_STARTUP_POLICY=disabled` and a one-line notice explaining why. Gentle Shell never stops or replaces a server already listening on `127.0.0.1:7437`, and rechecks on every launch.

Shared and agent installations keep their existing memory setup; this decision applies to Separate only. Apart from your own Engram selections, your `PATH`, tokens and other settings are never passed to the session or the server.

## Launch custody: artefacts versus runtime state

Every launch re-walks the **installed artefacts** with the complete per-file
owner, DACL, reparse, NTFS, hard-link and selection-name checks and the bounds
below, and compares supervisor, runtimes, helpers and source bytes with their
retained authorities. There is no size/mtime shortcut.

**Runtime state** written after publication by the owned tools is not an
artefact: `home` (GOPATH/GOMODCACHE, set explicitly), `state` (GOCACHE),
`tmp`, `runtime\cache` (npm), `agent\sessions` (Pi names sessions after the
caller CWD) and `agent\npm` (the agent's own npm package tree, where
user-installed Pi extensions place their native binaries). Launch walks them
recursively with the same per-entry owner,
DACL, reparse, hard-link, regular-file and resource checks as artefacts. The
single file-count bound includes them; the per-file (32 MiB) and aggregate
(2 GiB) byte bounds count installed artefacts only — runtime state below
these fixed roots is exempt, because caches, sessions and agent-managed
packages are not installed artefacts and grow with use. The only remaining
difference is naming: names
strictly **below** these fixed roots are data and may contain `!`, `%`, `&`
or `^` (Go's escaped module paths, CWD-named sessions). The roots, their
ancestors, artefacts and bindings keep the strict names.

`agent\settings.json` keeps exact `packages`/`npmCommand` and the codemode
exclusion. Following the pinned Pi 1.0.0 `SettingsManager`, it also accepts
the UI-written typed scalars `lastChangelogVersion`, `defaultProvider`,
`defaultModel`, `defaultThinkingLevel` and a path-free `theme` name. Every
other key (resources, skills, prompts, themes, shell paths, editors, session
redirection, proxies, trust and telemetry) is still refused, including other
`/settings` toggles; those remain an unqualified usability limit.

Cancellation of `shell install` signals a session-local event first. The
worker cancels its own context, terminates the remaining members of its own
Job Object (only after reading back its exact supervisor limits), and removes
its stage only when the stage identity and complete alias-free inventory
still match. After 120 seconds the supervisor kills the job; any uncertain or
remaining stage is preserved and reported, never removed by pattern.

Job committed-memory limits do not claim to disable Windows' pagefile.
Ownership controls assume cooperative same-account actors; they are not
hostile same-SID custody, loaded-byte attestation or escaped-descendant immunity.

Bootstrap bounds: Node ZIP 64 MiB, Go ZIP 128 MiB, tools 32 MiB; authenticated
bootstrap executables up to 128 MiB; complete Windows inventory up to 2 GiB of
installed artefacts (runtime state below its fixed roots is exempt).
The old Linux controls and frozen Linux work are unchanged.

## Acceptance still required

- [ ] Original exact-head formatting, builds and applicable tests pass.
- [ ] Credentialless, resource-bounded **actual Windows 10 22H2 and Windows 11 x64** laboratories are independently established.
- [ ] A user installs through the existing TUI, not a fake installer or helper.
- [ ] Both owned bindings open authentic UIs and settle their exits.
- [ ] A launch after real Go module/build cache use, a model/theme change and a `!` CWD session opens again.
- [ ] A canceled installation (timeout and Ctrl-C) leaves no owned stage and no foreign deletion.
- [ ] Caller CWD/console/foreground and personal configuration/project preimages are preserved.
- [ ] Required target checks and exact-head Windows smoke pass before ready-for-review.

`shell-windows-crosscheck.yml` runs formatting, portable TUI tests, JavaScript
syntax and Windows cross-compilation in a bounded Linux Guest. It explicitly
does **not** run Windows, establish a Windows laboratory or qualify this feature.
After successful checks it exports the exact-head Windows product and test
executables with a source-commit record and SHA256 manifest. These are inert
qualification artifacts, not a signed release: extract and execute them only
inside the qualified isolated Windows Guest, never on the operator's system.
Shared, update, force/recovery, Darwin, registration and the full Ready contract
are outside this minimum change.

## Integration and rollback

The feature starts from Main, not the unmerged Linux PR #5242. It reuses that
installer's TUI/request vocabulary without importing the large Linux backend.
When Linux is integrated by a separately authorized maintainer, reconcile the
shared portable route and unsupported-platform build tag; do not replace a
working Linux backend with this change's unsupported-platform stub.

Rollback removes the early `shell` app route and the new Windows installer,
helper, tests, documentation and static-check workflow together. It does not
remove a user's existing Pi, project, personal configuration or installed data.
Delivery leaf: #5271 under canonical cross-platform tracker #4935. No Main
merge, release or issue closure is authorized by this candidate.
