//go:build !windows && !darwin

package cli

// Linux contract. Other non-Windows hosts reuse it only to reach the
// backend's unsupported-platform refusal; it grants them no support.
const shellInstallHelp = `gentle-ai shell --help      print this help without starting a supervisor
gentle-ai shell install --target /owned/private-parent/shell --mode separate
  --mode shared --prefix /owned/selected-prefix --agent /owned/selected-agent
  --inspect                 print physical-selection confirmation without effects
  --confirm SHA256          approve that exact inspected selection
  --accept-root-risk        root opt-in: accepts the disabled private sandbox,
                            shows the same warning as the TUI acceptance screen
No flags: dedicated installer TUI. Commands live in TARGET/bin, outside npm's bin.
Installation also writes pinned fd and rg helpers to AGENT/bin, which stock Pi
prefers over PATH: the private agent (Separate) or the selected --agent (Shared).
Shared creates AGENT/bin/fd and AGENT/bin/rg; existing tools refuse before changes.
gentle-ai shell launch ROOT [PI_ARGS...]
  Launch the selected stock Pi; normal use is through TARGET/bin/pi or gentle-shell.
gentle-ai shell launch-pnpm ROOT pi|gentle-shell [ARGS...]
  Launch the selected authenticated PNPM entry through the same qualified worker.
gentle-ai shell recover ROOT inspect
  Replace inspect with its printed confirmation to restore shared preimages.
gentle-ai shell limits [--cpus N] [--memory SIZE] [--swap SIZE] [--tasks N] [--reset]
  Show or set the Gentle Shell unit budget for the next launch (SIZE: 512M, 12G).
  Flags left out keep their value; --reset restores 4 CPUs, 8G, no swap, 512 tasks.
Requires Linux amd64 and qualified cgroup limits or an existing delegated
systemd user manager >=254. No sudo, delegation creation or container fallback.
Root is refused by default: --accept-root-risk or the TUI acceptance screen
records the explicit warning consent; the sandbox stays disabled for root.
No --channel: channel selection is Windows-only.
`
const shellInstallTitle = "Gentle Shell Linux user installer"
