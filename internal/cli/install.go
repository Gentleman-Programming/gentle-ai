package cli

import (
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/catalog"
	"github.com/gentleman-programming/gentle-ai/v5/internal/telemetry"
)

type InstallFlags struct {
	Agents     []string
	Components []string
	Skills     []string
	Persona    string
	Preset     string
	SDDMode    string
	Scope      string
	Channel    string
	DryRun     bool

	NoTelemetry bool

	ForceCommunityTools bool

	OpenCodeBackgroundSubagents    string
	OpenCodeBackgroundSubagentsSet bool

	PiBackgroundSubagents    string
	PiBackgroundSubagentsSet bool

	PiExcludePackages []string

	ClaudeOrchestratorModules bool
}

const installChannelHelp = "Gentle AI channel: stable (default), beta, or nightly (alias for beta) — env: GENTLE_AI_CHANNEL"

// helpAgents and helpComponents list the values the flags accept, from the same
// catalog that validates them.
func helpAgents() string {
	names := []string{}
	for _, agent := range catalog.AllAgents() {
		names = append(names, string(agent.ID))
	}
	return helpValues(names)
}

func helpComponents() string {
	names := []string{}
	for _, component := range catalog.MVPComponents() {
		names = append(names, string(component.ID))
	}
	return helpValues(names)
}

// helpValues sorts names and wraps them under the flag descriptions.
func helpValues(names []string) string {
	const indent = "                                     "
	sort.Strings(names)
	var text strings.Builder
	line := indent
	for i, name := range names {
		if i < len(names)-1 {
			name += ","
		}
		if line != indent && len(line)+len(name) > 100 {
			text.WriteString(strings.TrimRight(line, " ") + "\n")
			line = indent
		}
		line += name + " "
	}
	text.WriteString(strings.TrimRight(line, " "))
	return text.String()
}

func PrintInstallHelp(w io.Writer) {
	fmt.Fprint(w, `USAGE
  gentle-ai install [flags]

FLAGS
  --agent, --agents <list>           Agents to install, comma-separated:
`+helpAgents()+`
  --component, --components <list>   Components to install, comma-separated:
`+helpComponents()+`
  --skill, --skills <list>           Skills to install (requires skills in the resolved plan)
  --persona gentleman|neutral|custom
                                     Persona to apply (requires persona in the resolved plan, except custom)
  --preset full-gentleman|ecosystem-only|minimal|custom
                                     Preset to apply
  --scope global|workspace           Install scope (env: GENTLE_AI_INSTALL_SCOPE)
  --channel stable|beta|nightly      Release channel; nightly is an alias for beta (env: GENTLE_AI_CHANNEL)
  --opencode-background-subagents=auto|on|off
                                     Resolve OpenCode capability and manage a launcher when eligible; env: GENTLE_AI_OPENCODE_BACKGROUND_SUBAGENTS
                                     auto inherits managed on/off, unsupported/unknown stays foreground, off removes only owned launchers
  --pi-background-subagents=auto|on|off
                                     Project the resolved Pi background-subagent policy for gentle-pi; env: GENTLE_AI_PI_BACKGROUND_SUBAGENTS
                                     auto inherits a saved on/off; with none saved, gentle-pi's default (on) applies and no file is written
                                     a saved off from before the default became on switches to on once; a later explicit off sticks
                                     only managed policy files are ever overwritten
  --pi-exclude-package <list>        Skip these managed Pi packages (exact sources, e.g. npm:gentle-pi; not npm:gentle-engram)
                                     during the pi install (env: GENTLE_AI_PI_EXCLUDE_PACKAGES); not saved in state
  --force-community-tools            Reinstall the selected community tools at @latest and re-run their reconcile
                                     even when the installed CLI is already current and reconciled; nothing is uninstalled first
  --claude-orchestrator-modules      No effect, kept for existing scripts: global Claude already loads the review
                                     lifecycle on demand by default (see docs/rollback.md)
  --no-telemetry                     Turn anonymous telemetry off before installing (same as gentle-ai telemetry disable)
                                     Privacy policy: `+telemetry.PrivacyPolicyURL+`
  --dry-run                          Preview plan without executing
  --help, -h                         Show this help

ISOLATED INSTALLS (absolute paths; all unset by default)
  GENTLE_AI_HOME=<dir>               Gentle AI state, backups and telemetry state instead of ~/.gentle-ai
  GENTLE_AI_PI_CONFIG_DIR=<dir>      gentle-pi config folder for persona.json and background-subagents.json
                                     instead of ~/.pi/gentle-ai (same folder as gentle-pi's GENTLE_PI_CONFIG_HOME)
  GENTLE_AI_ENGRAM_BIN=<file>        Use this Engram executable: no brew, download, go install or PATH change,
                                     and dependency detection runs no git, curl, node, npm, brew or go command

PI ENGRAM
  If the local Engram core lacks instance-id, install keeps the managed files
  but exits with a verification error. Upgrade the named core before retrying.

ORPHAN MODIFIERS
  Rerun gentle-ai install with the required consumer added to your existing
  component list, or remove the modifier. Components are not added automatically.
`)
}

func ParseInstallFlags(args []string) (InstallFlags, error) {
	var opts InstallFlags

	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(ioDiscard{})
	registerListFlag(fs, "agent", &opts.Agents)
	registerListFlag(fs, "agents", &opts.Agents)
	registerListFlag(fs, "component", &opts.Components)
	registerListFlag(fs, "components", &opts.Components)
	registerListFlag(fs, "skill", &opts.Skills)
	registerListFlag(fs, "skills", &opts.Skills)
	fs.StringVar(&opts.Persona, "persona", "", "persona to apply")
	fs.StringVar(&opts.Preset, "preset", "", "preset to apply")
	fs.StringVar(&opts.Scope, "scope", "", "install scope: global (default) or workspace — env: GENTLE_AI_INSTALL_SCOPE")
	fs.StringVar(&opts.Channel, "channel", "", installChannelHelp)
	fs.StringVar(&opts.OpenCodeBackgroundSubagents, "opencode-background-subagents", "", "--opencode-background-subagents=auto|on|off; env: GENTLE_AI_OPENCODE_BACKGROUND_SUBAGENTS; eligible versions use a managed launcher")
	fs.StringVar(&opts.PiBackgroundSubagents, "pi-background-subagents", "", "--pi-background-subagents=auto|on|off; env: GENTLE_AI_PI_BACKGROUND_SUBAGENTS; the resolved policy is projected for gentle-pi")
	registerListFlag(fs, "pi-exclude-package", &opts.PiExcludePackages)
	fs.BoolVar(&opts.ClaudeOrchestratorModules, "claude-orchestrator-modules", false, "no effect, kept for existing scripts: global Claude already loads the review lifecycle on demand by default")
	fs.BoolVar(&opts.ForceCommunityTools, "force-community-tools", false, "reinstall the selected community tools at @latest and re-run their reconcile even when the installed CLI is current")
	fs.BoolVar(&opts.NoTelemetry, "no-telemetry", false, "turn anonymous telemetry off before installing")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "preview plan without executing")

	if err := fs.Parse(args); err != nil {
		return InstallFlags{}, err
	}

	if fs.NArg() > 0 {
		return InstallFlags{}, fmt.Errorf("unexpected install argument %q", fs.Arg(0))
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "opencode-background-subagents":
			opts.OpenCodeBackgroundSubagentsSet = true
		case "pi-background-subagents":
			opts.PiBackgroundSubagentsSet = true
		}
	})

	return opts, nil
}

type csvListFlag struct {
	values *[]string
}

func (f csvListFlag) String() string {
	if f.values == nil {
		return ""
	}

	return strings.Join(*f.values, ",")
}

func (f csvListFlag) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		*f.values = append(*f.values, item)
	}

	return nil
}

func registerListFlag(fs *flag.FlagSet, name string, values *[]string) {
	fs.Var(csvListFlag{values: values}, name, "comma-separated list")
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) {
	return len(p), nil
}
