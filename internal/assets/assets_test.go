package assets

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestODDOnlyEmbeddedInventory guards every shipped runtime, not just one
// install layout. Mixed orchestrators are retained and rewritten separately.
func TestODDOnlyEmbeddedInventory(t *testing.T) {
	var forbidden []string
	orchestrators := map[string]bool{}
	err := fs.WalkDir(FS, ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		parts := strings.Split(path, "/")
		name := entry.Name()
		for _, part := range parts {
			if strings.HasPrefix(part, "sdd-") || strings.HasPrefix(part, "gentle-sdd-") || part == "sdd" || part == "openspec-convention.md" {
				// Existing orchestrators are mixed ODD/RDD assets; their
				// SDD content must be rewritten, not removed wholesale.
				if name != "sdd-orchestrator.md" {
					forbidden = append(forbidden, path)
				}
				break
			}
		}
		if name == "orchestrator.md" || name == "sdd-orchestrator.md" {
			orchestrators[parts[0]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(orchestrators) == 0 {
		t.Fatal("embedded inventory has no retained orchestrator assets")
	}
	for _, runtime := range []string{"claude", "opencode", "gemini", "antigravity", "codex", "cursor", "kiro", "kimi", "hermes", "generic", "qwen", "windsurf"} {
		if !orchestrators[runtime] {
			t.Errorf("%s lost its ODD/RDD orchestrator asset", runtime)
		}
	}
	if len(forbidden) != 0 {
		t.Errorf("embedded inventory still ships SDD-only assets: %s", strings.Join(forbidden, ", "))
	}
}

// TestKimiInstalledPromptAndAgentReferences guards the embedded Kimi entrypoints
// rather than only the standalone orchestrator asset.
func TestKimiInstalledPromptAndAgentReferences(t *testing.T) {
	prompt := MustRead("kimi/KIMI.md")
	agent := MustRead("kimi/agents/gentleman.yaml")
	for path, content := range map[string]string{"kimi/KIMI.md": prompt, "kimi/agents/gentleman.yaml": agent} {
		if match := regexp.MustCompile(`(?i)\bsdd(?:[-/]|\b)|spec-driven|openspec`).FindString(content); match != "" {
			t.Errorf("%s offers retired SDD reference %q", path, match)
		}
	}
	for _, include := range []string{"strict-tdd-mode.md", "agent-routing.md"} {
		if !strings.Contains(prompt, `{% include "`+include+`" ignore missing %}`) {
			t.Errorf("Kimi system prompt lost %s", include)
		}
	}
	if !strings.Contains(MustRead("kimi/orchestrator.md"), "Organic Driven Development Is The Default Workflow") ||
		!strings.Contains(MustRead("kimi/orchestrator.md"), "Review Execution Contract") {
		t.Error("Kimi ODD/RDD orchestrator asset is missing its active contracts")
	}
	if !strings.Contains(agent, "name: gentleman") || !strings.Contains(agent, "extend: default") {
		t.Error("Kimi gentleman agent lost its identity/default extension")
	}
	// Check each configured subagent path against the embedded inventory; no
	// user-owned installed files are read or modified by this contract test.
	refs := regexp.MustCompile(`(?m)^\s+(?:system_prompt_path|path): (\S+)\s*$`).FindAllStringSubmatch(agent, -1)
	if len(refs) == 0 {
		t.Fatal("Kimi gentleman agent has no system prompt reference")
	}
	for _, ref := range refs {
		var path string
		switch {
		case strings.HasPrefix(ref[1], "../"):
			path = "kimi/" + strings.TrimPrefix(ref[1], "../")
		case strings.HasPrefix(ref[1], "./"):
			path = "kimi/agents/" + strings.TrimPrefix(ref[1], "./")
		default:
			t.Errorf("unexpected Kimi agent reference %q", ref[1])
			continue
		}
		if _, err := fs.Stat(FS, path); err != nil {
			t.Errorf("Kimi agent reference %s is not embedded: %v", path, err)
		}
	}
}

// TestSharedReferencesDoNotAdvertiseSDD checks the content installed under
// skills/_shared, not only the skill names in the embedded inventory.
func TestSharedReferencesDoNotAdvertiseSDD(t *testing.T) {
	entries, err := fs.ReadDir(FS, "skills/_shared")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no shared references embedded")
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := "skills/_shared/" + entry.Name()
		t.Run(entry.Name(), func(t *testing.T) {
			for lineNumber, line := range strings.Split(MustRead(path), "\n") {
				if sharedReferenceInvitesSDD(line) {
					t.Errorf("%s:%d advertises retired workflow: %s", path, lineNumber+1, line)
				}
			}
		})
	}
}

func sharedReferenceInvitesSDD(line string) bool {
	lower := strings.ToLower(line)
	// Historical negative controls are evidence, not instructions.
	if strings.Contains(lower, "historical negative control:") {
		return false
	}
	return regexp.MustCompile(`\bsdd\b|sdd[-/]|openspec|spec-driven`).MatchString(lower)
}

func TestSharedReferenceNegativeControls(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"Historical negative control: do not run sdd-apply or create OpenSpec files.", false},
		{"<!-- odd-orchestrator-section:Language Domain Contract:start -->", false},
		{"<!-- sdd-orchestrator-section:Language Domain Contract:start -->", true},
		{"Run sdd-apply and persist in openspec/.", true},
		{"Use spec-driven development for this task.", true},
	} {
		if got := sharedReferenceInvitesSDD(tc.line); got != tc.want {
			t.Errorf("sharedReferenceInvitesSDD(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestClaudeODDOnlyOrchestrator(t *testing.T) {
	content := MustRead("claude/orchestrator.md")
	for _, required := range []string{
		"{{GENTLE_AI_ODD_SECTION:Organic Driven Development Is The Default Workflow (MANDATORY)}}",
		"{{GENTLE_AI_ODD_SECTION:Language Domain Contract}}",
		"{{GENTLE_AI_ODD_SECTION:Delegated Verification Gate (MANDATORY)}}",
		"Lossless Blocking Prompts", "Gentle AI Provider Defect Handoff",
		"Native Checking Contract", "Review Execution Contract", "#### Delegation Triggers", // S9 C4 renamed the heading
		"worker classes, not installed named agents", "Claude ODD worker assignments",
		"Agent tool `model` and `effort`", "including when to omit `effort`",
	} {
		if !strings.Contains(content, required) {
			t.Errorf("Claude orchestrator missing %q", required)
		}
	}
	for _, forbidden := range []string{
		"{{GENTLE_AI_SDD_SECTION:", "SDD Workflow", "SDD Edit-Authority", "sdd-apply",
		"sdd-verify", "sdd-orchestrator-workflow.md", "optional SDD", "Optional SDD rule",
		"sdd-model-assignments", "SDD phase", "OpenSpec", "{{GENTLE_AI_RESEARCH_LIFECYCLE}}",
		"2.1.292", // The routing table owns the effort compatibility rule.
	} {
		if strings.Contains(content, forbidden) {
			t.Errorf("Claude orchestrator retains %q", forbidden)
		}
	}
}

func TestCodexEmbeddedOrchestratorDoesNotPromiseUninstalledAssignments(t *testing.T) {
	content := MustRead("codex/orchestrator.md")
	if strings.Contains(content, "{{CODEX_ODD_ASSIGNMENTS}}") {
		t.Fatal("embedded Codex orchestrator has no installed renderer for ODD assignments")
	}
	if !strings.Contains(content, "worker classes, not installed named agents") {
		t.Fatal("Codex orchestrator must identify the delegation boundary")
	}
}

func TestPrimaryODDOnlyOrchestrator(t *testing.T) {
	for _, runtime := range []string{"codex", "opencode", "generic"} {
		t.Run(runtime, func(t *testing.T) {
			content := MustRead(runtime + "/orchestrator.md")
			for _, required := range []string{
				"{{GENTLE_AI_ODD_SECTION:Organic Driven Development Is The Default Workflow (MANDATORY)}}",
				"{{GENTLE_AI_ODD_SECTION:Delegated Verification Gate (MANDATORY)}}",
				"Lossless Blocking Prompts", "Gentle AI Provider Defect Handoff",
				"#### Delegation Triggers", "Native Checking Contract", "Review Execution Contract", // S9 C4 renamed the heading
			} {
				if !strings.Contains(content, required) {
					t.Errorf("missing %q", required)
				}
			}
			for _, forbidden := range []string{
				"{{GENTLE_AI_SDD_SECTION:", "{{GENTLE_AI_RESEARCH_LIFECYCLE}}",
				"SDD Workflow", "SDD Edit-Authority", "SDD Session Preflight", "sdd-apply",
				"sdd-verify", "sdd-init", "sdd-model-assignments", "optional SDD",
				"Optional SDD rule", "SDD phase", "OpenSpec", "openspec", "{{CODEX_PHASE_EFFORTS}}",
			} {
				if strings.Contains(content, forbidden) {
					t.Errorf("retains %q", forbidden)
				}
			}
			if runtime == "opencode" {
				for _, required := range []string{"Delegation Visibility (OpenCode Desktop)", "`gentle-ai-explore`", "`gentle-ai-worker`", "`gentle-ai-verify`", "Sub-Agent Launch Deduplication", "Sub-Agent Context Protocol"} {
					if !strings.Contains(content, required) {
						t.Errorf("missing OpenCode contract %q", required)
					}
				}
			}
			if runtime == "codex" {
				for _, required := range []string{"Capability Check", "Blocking Delegation Contract", "Skill Loading for Delegation", "Graceful Degradation Path"} {
					if !strings.Contains(content, required) {
						t.Errorf("missing Codex contract %q", required)
					}
				}
			}
		})
	}
}

// TestRemainingODDOnlyOrchestrators covers mixed prompts retained for migration.
// Their RDD, language, and delegation contracts must survive SDD removal.
func TestRemainingODDOnlyOrchestrators(t *testing.T) {
	for _, runtime := range []string{"antigravity", "cursor", "gemini", "hermes", "kimi", "kiro", "qwen", "windsurf"} {
		t.Run(runtime, func(t *testing.T) {
			content := MustRead(runtime + "/orchestrator.md")
			for _, required := range []string{
				"{{GENTLE_AI_ODD_SECTION:Organic Driven Development Is The Default Workflow (MANDATORY)}}",
				"{{GENTLE_AI_ODD_SECTION:Language Domain Contract}}",
				"{{GENTLE_AI_ODD_SECTION:Delegated Verification Gate (MANDATORY)}}",
				"Lossless Blocking Prompts", "Gentle AI Provider Defect Handoff",
				"#### Delegation Triggers", "Native Checking Contract", "Review Execution Contract", // S9 C4 renamed the heading
			} {
				if !strings.Contains(content, required) {
					t.Errorf("missing %q", required)
				}
			}
			for _, forbidden := range []string{
				"{{GENTLE_AI_SDD_SECTION:", "{{GENTLE_AI_RESEARCH_LIFECYCLE}}",
				"SDD Workflow", "SDD Edit-Authority", "SDD Session Preflight", "sdd-apply",
				"sdd-verify", "sdd-init", "sdd-model-assignments", "optional SDD",
				"Optional SDD rule", "SDD phase", "OpenSpec", "openspec",
			} {
				if strings.Contains(content, forbidden) {
					t.Errorf("retains %q", forbidden)
				}
			}
		})
	}
}

// TestOpenCodeTelemetryRuntimePlugin uses a hermetic Node subprocess and a fake
// native boundary. Fixture is published V1 (not V2):
// https://unpkg.com/@opencode-ai/plugin@1.18.30/dist/index.d.ts
// https://unpkg.com/@opencode-ai/sdk@1.18.30/dist/gen/types.gen.d.ts
func TestOpenCodeTelemetryRuntimePlugin(t *testing.T) {
	source, err := Read("opencode/plugins/telemetry-runtime.ts")
	if err != nil {
		t.Fatal(err)
	}
	// No filesystem, retry timer, identity cache or native self-spawn may be
	// introduced by the host adapter. Native no-disk behavior has HTTP tests.
	for _, forbidden := range []string{"node:fs", "node:crypto", "sessionID", "info.id", "batch_id", "setTimeout(", "setInterval(", "MAX_ATTEMPTS", "new Map", `"flush"`, `"ingest"`} {
		if strings.Contains(string(source), forbidden) {
			t.Fatalf("runtime plugin contains %s", forbidden)
		}
	}
	const harness = `import { strict as assert } from "node:assert"
import childProcess from "node:child_process"
import { syncBuiltinESMExports } from "node:module"
const calls = []
const held = []
childProcess.execFile = (file, args, options, callback) => {
  assert.equal(file,"gentle-ai")
  assert.deepEqual(args,["telemetry","runtime","opencode","--json"])
  assert.equal(options.timeout,4000); assert.equal(options.maxBuffer,1024)
  const call = { args, body: "", killed:false }; calls.push(call)
  held.push(callback)
  return { stdin: { on() {}, end(body) { call.body = body || "" } }, kill() {call.killed=true} }
}
syncBuiltinESMExports()
const { default: plugin } = await import("./plugin.mts")
for (const key of ["DO_NOT_TRACK","GENTLE_AI_TELEMETRY","CI","GITHUB_ACTIONS"]) delete process.env[key]
const hooks = await plugin({})
const tick = async () => { await new Promise(resolve => setImmediate(resolve)) }
const info = { role:"assistant", time:{created:1,completed:2}, providerID:"anthropic", modelID:"claude-opus-5", mode:"sdd-apply", path:{cwd:"PRIVATE_PATH"}, parts:["PRIVATE_PROMPT"], error:{name:"APIError",data:{statusCode:429,message:"PRIVATE_ERROR"}} }
// No source identifiers are necessary or read, even locally.
Object.defineProperty(info,"id",{get(){throw new Error("source id read")}})
Object.defineProperty(info,"sessionID",{get(){throw new Error("session id read")}})
const event = value => hooks.event({event:{type:"message.updated",properties:{info:value}}})
await event({...info,role:"user"}); await event({...info,time:{created:1}}); await event({...info,summary:true})
assert.equal(calls.length,0)
for(const [key,value] of [["DO_NOT_TRACK"," yes "],["CI","true"],["GITHUB_ACTIONS","yes"],["GENTLE_AI_TELEMETRY","0"]]) {
 process.env[key]=value;await event(info);delete process.env[key]
}
assert.equal(calls.length,0)
// The native callback is deliberately held: it represents blocked HTTP. The
// hook must resolve now, without waiting for the process or its network result.
let returned=false
void event(info).then(()=>{returned=true})
await tick();assert.equal(returned,true);assert.equal(calls.length,1)
assert(!calls[0].body.includes("PRIVATE"))
const envelope=JSON.parse(calls[0].body)
assert.deepEqual(Object.keys(envelope).sort(),["info","schema"])
assert.equal(envelope.schema,"gentle-ai.telemetry-opencode/v1")
assert.equal(envelope.info.agent,"sdd-apply")
assert.equal(envelope.info.tokens,undefined)
held.shift()(new Error("PRIVATE_NATIVE_ERROR"),"")
await tick();await tick();assert.equal(calls.length,1) // failure never retries
await event(info);assert.equal(calls.length,2) // a new event is a new attempt
held.shift()(null,JSON.stringify({schema:"gentle-ai.telemetry-runtime-send/v1",decision:"discarded"}))
await tick();assert.equal(calls.length,2) // discarded metrics stay discarded
await event({...info,mode:"x".repeat(65)});assert.equal(calls.length,3)
assert.equal(JSON.parse(calls[2].body).info.agent,undefined);held.shift()(null,"")
await event({...info,mode:"bad\nagent"});assert.equal(calls.length,4)
assert.equal(JSON.parse(calls[3].body).info.agent,undefined);held.shift()(null,"")
// No backlog: saturation discards new events rather than scheduling work.
for(let i=0;i<100;i++) await event(info)
assert.equal(held.length,32);assert.equal(calls.length,36)
for(const cb of held.splice(0))cb(new Error("timeout"),"")
await tick();assert.equal(calls.length,36)
await event({...info,modelID:"x".repeat(16385)});assert.equal(calls.length,36)
await event(info);assert.equal(calls.length,37)
await hooks.dispose();assert.equal(calls[36].killed,true)
await event(info);await tick();assert.equal(calls.length,37)
console.log("ok")
`
	output, log, _ := runOpenCodeTransportPluginHarness(t, map[string]string{"plugin.mts": string(source)}, harness, "#!/bin/sh\nexit 99\n")
	if output != "ok\n" || log != "" {
		t.Fatal("unexpected plugin output or native process")
	}
}

// retiredWorkRunCeremonyTokens enumerates the managed-WorkRun control-plane
// vocabulary that organic routing retires. Prompt assets are the one place this
// ceremony can outlive its Go source, because nothing compiles them — so every
// token is checked against every orchestrator instead of a sample.
var retiredWorkRunCeremonyTokens = []string{
	"work-capabilities",
	"work-start",
	"work-advance",
	"work-route",
	"work-status",
	"work-transition",
	"work-reconcile",
	"work-verification-decide",
	"WorkRun",
	"authorizedTransition",
	"Capability stop rule",
	"connectorSessionRef",
	"GENTLE_AI_PRODUCTIVE_RUNTIME",
	"{{GENTLE_AI_RUNTIME_AGENT_ID}}",
	"--contract gentle-ai.work-",
}

func TestODDOrchestratorsCarryNoRetiredWorkRunCeremony(t *testing.T) {
	paths := allODDOrchestratorAssetPaths(t)

	for _, path := range paths {
		// Fold case so a re-cased reintroduction ("workrun", "WORK-START")
		// cannot slip past the guard.
		content := strings.ToLower(MustRead(path))
		for _, token := range retiredWorkRunCeremonyTokens {
			t.Run(path+"#"+token, func(t *testing.T) {
				if strings.Contains(content, strings.ToLower(token)) {
					t.Fatalf("%s retains retired WorkRun ceremony token %q", path, token)
				}
			})
		}
	}
}

// pain-point-iteration S9 C4: delegation triggers hold only when their
// condition truly holds (none by default, inline when in doubt), and a writer
// unit is one independent behavior with its code, tests, and docs and several
// minutes of work, never a test/doc/code split or a dependent delivery.
func TestOrchestratorsDelegateOnlyWhenATriggerTrulyHolds(t *testing.T) {
	for _, path := range allODDOrchestratorAssetPaths(t) {
		content := MustRead(path)
		for _, required := range []string{
			"#### Delegation Triggers",
			"Each trigger holds only when its condition truly holds, and only then is it mandatory; no trigger holds by default, and when in doubt work inline.",
			"parallel units launched together in one turn (two or more independent units of behavior with disjoint edit surfaces, each needing several minutes of work: several files or roughly 100+ changed lines, because a subagent spends one to two minutes reading before it writes) or the context backstop",
			"A unit is one independent piece of behavior with its code, tests, and docs together: never split one behavior into test, docs, and code writers, and a delivery that depends on another is not independent; several small independent changes run inline, one after another.",
		} {
			if !strings.Contains(content, required) {
				t.Errorf("%s missing delegation-trigger clause %q", path, required)
			}
		}
		for _, retired := range []string{"Mandatory Delegation Trigger", "each clearly heavier than starting a subagent"} {
			if strings.Contains(content, retired) {
				t.Errorf("%s keeps retired %q", path, retired)
			}
		}
	}
	shared := MustRead("skills/_shared/odd-orchestrator-sections.md")
	for _, required := range []string{
		"only when a Delegation Trigger's condition truly holds and names a reason",
		// The trigger-holds rule (only when its condition truly holds, then
		// mandatory, none by default, inline when in doubt) is pinned once per
		// asset under #### Delegation Triggers above; the shared section keeps
		// only the clause no asset restates.
		"Delegation follows named reasons, never size or complexity alone.",
		"A writer reason is parallel units launched together in one turn (independent units of behavior, each with its code, tests, and docs and several minutes of work) or the context backstop",
	} {
		if !strings.Contains(shared, required) {
			t.Errorf("shared orchestrator sections missing %q", required)
		}
	}
	if strings.Contains(shared, "Mandatory Delegation Trigger") {
		t.Error("shared orchestrator sections keep the retired Mandatory Delegation Trigger framing")
	}
}

// gentle-ai#6067 (Gentle Shell parity): parallel writer units launch together
// in one turn, or a parent launches one per turn and they run one after
// another. "Background mode" is a Gentle Shell setting the hand-maintained
// assets' runtimes do not define, so only Pi's routing render names it.
func TestShippedAssetsLaunchParallelUnitsInOneTurn(t *testing.T) {
	const launch = "launched together"
	const backgroundMode = "in background when background mode is on"
	err := fs.WalkDir(FS, ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		content := MustRead(path)
		for rest := content; ; {
			i := strings.Index(rest, launch)
			if i < 0 {
				break
			}
			rest = rest[i+len(launch):]
			if !strings.HasPrefix(rest, " in one turn") {
				t.Errorf("%s says %q without \"in one turn\"", path, launch)
			}
		}
		if strings.Contains(content, backgroundMode) {
			t.Errorf("%s names %q, a setting its runtime does not define", path, backgroundMode)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOrchestratorsProjectOrganicRouting(t *testing.T) {
	paths := allODDOrchestratorAssetPaths(t)

	for _, path := range paths {
		content := MustRead(path)
		for _, required := range []string{
			// pain-point-iteration S9 C4 renamed the heading: triggers hold only
			// when their condition truly holds, so they are no longer "Mandatory".
			"#### Delegation Triggers",
			"Evidence budget rule", "one parallel batch",
			"Mapping rule", "one read-only explorer",
			"Write rule", "delegate a writer only for a named reason",
			"parallel writers follow the **Parallel writers** rule under `## Implementation Routing`",
			"Context rule", "reading that prepares a write", "broad research",
			"delegated direct",
		} {
			if !strings.Contains(strings.ToLower(content), strings.ToLower(required)) {
				t.Fatalf("%s missing organic routing/native authority contract %q", path, required)
			}
		}
		for _, retired := range []string{
			"#### Review Lens Selection", "run exactly ONE lens", "run the full 4R set",
			"review/start(target)", "gentle-ai.review-integration/v1 --next-transition",
		} {
			if strings.Contains(content, retired) {
				t.Fatalf("%s retained prompt-owned review ceremony %q", path, retired)
			}
		}
		// gentle-shell#1731: writers are delegated for a reason, and parallel
		// writers follow one rule instead of a single-writer ban.
		for _, retired := range []string{
			"a large task delegates one writer per task", "one writer per task",
			"Use a single writer thread", "Preserve one writer thread",
			"Keep one writer and", "Keep one writer.", "Keep one writer;",
		} {
			if strings.Contains(content, retired) {
				t.Fatalf("%s retained size-based or single-writer routing %q", path, retired)
			}
		}

		delegationHeading := "### Delegation Rules"
		if path == "codex/orchestrator.md" {
			delegationHeading = "## General Delegation Rules (Always Active)"
		}
		start := strings.Index(content, delegationHeading)
		end := strings.Index(content, "#### Delegation Triggers")
		if start < 0 || end <= start {
			t.Fatalf("%s missing bounded general delegation section", path)
		}
		delegation := content[start:end]
		for _, required := range []string{"delegated direct", "does this inflate"} {
			if !strings.Contains(strings.ToLower(delegation), strings.ToLower(required)) {
				t.Fatalf("%s general delegation section missing route-neutral clause %q", path, required)
			}
		}
		for _, forbidden := range []string{
			"4+ files) | — | ✅ `sdd-explore`",
			"4+ files) | — | ✅ run as sdd-explore",
			"multiple files, new logic) | — | ✅ run as sdd-apply",
			"tests, builds, installs | — | ✅ `sdd-verify`",
			"Phase boundaries are not optional",
		} {
			if strings.Contains(delegation, forbidden) {
				t.Fatalf("%s general delegation section routes ordinary work through SDD %q", path, forbidden)
			}
		}
	}
}

func TestAllShippedOrchestratorsKeepDeliveryUnmanaged(t *testing.T) {
	const ordinaryDelivery = "Commit, push, PR, direct-main, emergency, and release gates are informational and unmanaged; ordinary repository policy decides delivery and they never reopen review for unchanged content."
	const receiptValidation = "Commit, push, PR, direct-main, emergency, and release gates validate the same exact owner-issued receipt/authorization"

	for _, path := range allSDDOrchestratorAssetPaths(t) {
		content := MustRead(path)
		if !strings.Contains(content, ordinaryDelivery) {
			t.Fatalf("%s does not leave delivery to ordinary repository policy", path)
		}
		if strings.Contains(content, receiptValidation) {
			t.Fatalf("%s retains receipt-gated delivery guidance", path)
		}
	}
}

func TestOrchestratorsRejectDelegationBypassLanguage(t *testing.T) {
	contents := make(map[string]string)
	for _, path := range allODDOrchestratorAssetPaths(t) {
		contents[path] = MustRead(path)
	}
	for path, content := range contents {
		for _, forbidden := range []string{
			"MUST delegate, complete the required fresh review/audit",
			"why delegation would be unsafe or wasteful",
			"delegate one writer or continue inline only if",
			"pause and delegate instead of silently continuing monolithically",
			"delegate a writer, or require a fresh review",
		} {
			if strings.Contains(content, forbidden) {
				t.Fatalf("%s contains delegation bypass wording %q", path, forbidden)
			}
		}

		contentWords := normalizedWords(content)
		for _, forbidden := range []string{
			"delegate a writer or require a fresh review",
		} {
			if strings.Contains(contentWords, normalizedWords(forbidden)) {
				t.Fatalf("%s contains equivalent delegation bypass wording %q", path, forbidden)
			}
		}
	}

	codex := contents["codex/orchestrator.md"]
	for _, forbidden := range []string{
		"## Solo Path (default)",
		"Run each SDD phase inline, in dependency order, without spawning sub-agents",
		"fall back to the **Solo path**",
		"complete it inline",
	} {
		if strings.Contains(codex, forbidden) {
			t.Fatalf("codex/orchestrator.md contains solo-path bypass wording %q", forbidden)
		}
	}
	for _, want := range []string{
		"### Blocking Delegation Contract",
		"Codex sub-agents MUST be treated as waited handoffs, not fire-and-forget background jobs.",
		"`wait_agent` for every spawned agent in that batch",
		"Parallel does not mean background",
		"## Graceful Degradation Path (tooling unavailable only)",
	} {
		if !strings.Contains(codex, want) {
			t.Fatalf("codex/orchestrator.md missing guarded degradation wording %q", want)
		}
	}
	for _, forbidden := range []string{
		"both `spawn_agent` calls before either `wait_agent`",
	} {
		if strings.Contains(codex, forbidden) {
			t.Fatalf("codex/orchestrator.md contains fire-and-forget delegation wording %q", forbidden)
		}
	}
}

// allODDOrchestratorAssetPaths discovers the shipped top-level runtime prompts.
// Requiring the known runtime roots prevents an accidentally empty glob or a
// dropped agent from silently narrowing the negative guards.
func allODDOrchestratorAssetPaths(t *testing.T) []string {
	t.Helper()
	paths, err := fs.Glob(FS, "*/orchestrator.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, runtime := range []string{"antigravity", "claude", "codex", "cursor", "gemini", "generic", "hermes", "kimi", "kiro", "opencode", "qwen", "windsurf"} {
		path := runtime + "/orchestrator.md"
		if !slices.Contains(paths, path) {
			t.Errorf("missing retained ODD orchestrator %s", path)
		}
	}
	if len(paths) == 0 {
		t.Fatal("no retained ODD orchestrator assets found")
	}
	return paths
}

func normalizedWords(s string) string {
	var b strings.Builder
	lastWasSpace := true
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastWasSpace = false
			continue
		}

		if !lastWasSpace {
			b.WriteByte(' ')
			lastWasSpace = true
		}
	}

	return strings.TrimSpace(b.String())
}

// TestAllEmbeddedAssetsAreReadable checks every shipped asset through the
// public reader and pins the ODD routing and review payloads that must survive.
func TestAllEmbeddedAssetsAreReadable(t *testing.T) {
	for _, path := range append(allODDOrchestratorAssetPaths(t),
		"skills/_shared/odd-orchestrator-sections.md",
		"skills/_shared/review-ledger-contract.md",
		"opencode/plugins/opencode-review-transport.ts",
		"claude/agents/review-risk.md",
		"skills/go-testing/SKILL.md",
	) {
		if _, err := fs.Stat(FS, path); err != nil {
			t.Errorf("retained ODD/review payload %s is missing: %v", path, err)
		}
	}
	count := 0
	err := fs.WalkDir(FS, ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		count++
		t.Run(path, func(t *testing.T) {
			content, err := Read(path)
			if err != nil {
				t.Fatalf("Read(%q) error = %v", path, err)
			}
			if len(strings.TrimSpace(content)) == 0 || len(content) < 50 {
				t.Fatalf("Read(%q) returned empty or suspiciously short content (%d bytes)", path, len(content))
			}
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("embedded asset inventory is empty")
	}
}

func TestOpenCodeEmbeddedAssetLayout(t *testing.T) {
	entries, err := FS.ReadDir("opencode")
	if err != nil {
		t.Fatalf("ReadDir(opencode) error = %v", err)
	}

	seen := map[string]bool{}
	for _, entry := range entries {
		seen[entry.Name()] = true
	}

	for _, name := range []string{"commands", "plugins", "agents", "persona-gentleman.md", "background-subagents.md", "orchestrator.md"} {
		if !seen[name] {
			t.Fatalf("opencode embedded assets missing %q", name)
		}
	}

	// #4471: the parity agent prompts ported from Gentle Shell's global
	// agents. Missing one here means a fresh install drops that agent.
	agentEntries, err := FS.ReadDir("opencode/agents")
	if err != nil {
		t.Fatalf("ReadDir(opencode/agents) error = %v", err)
	}
	wantAgents := map[string]bool{
		"gentle-ai-explore.md": true, "gentle-ai-verify.md": true, "gentle-ai-worker.md": true,
		"jd-judge-a.md": true, "jd-judge-b.md": true, "jd-fix-agent.md": true,
		"review-risk.md": true, "review-readability.md": true, "review-reliability.md": true, "review-resilience.md": true,
	}
	if len(agentEntries) != len(wantAgents) {
		t.Fatalf("opencode agents count = %d, want %d parity agents", len(agentEntries), len(wantAgents))
	}
	for _, entry := range agentEntries {
		delete(wantAgents, entry.Name())
	}
	for name := range wantAgents {
		t.Fatalf("opencode embedded agents missing %q", name)
	}

	commandEntries, err := FS.ReadDir("opencode/commands")
	if err != nil {
		t.Fatalf("ReadDir(opencode/commands) error = %v", err)
	}
	if len(commandEntries) != 2 {
		t.Fatalf("opencode commands count = %d, want 2 retained commands", len(commandEntries))
	}
	wantCommands := map[string]bool{"skill-creator.md": true, "skill-registry.md": true}
	for _, entry := range commandEntries {
		delete(wantCommands, entry.Name())
	}
	for name := range wantCommands {
		t.Fatalf("opencode embedded commands missing %q", name)
	}

	pluginEntries, err := FS.ReadDir("opencode/plugins")
	if err != nil {
		t.Fatalf("ReadDir(opencode/plugins) error = %v", err)
	}
	if len(pluginEntries) != 5 {
		t.Fatalf("opencode plugins count = %d, want 5 retained plugins", len(pluginEntries))
	}
	wantPlugins := map[string]bool{"telemetry-runtime.ts": true, "model-variants.ts": true, "odd-runtime.ts": true, "opencode-review-transport.ts": true, "skill-registry.ts": true}
	for _, entry := range pluginEntries {
		if !wantPlugins[entry.Name()] {
			t.Fatalf("unexpected plugin entry = %q", entry.Name())
		}
	}
}

func TestOpenCodeBackgroundPolicyMarkersAreBalanced(t *testing.T) {
	content := MustRead("opencode/background-subagents.md")
	const (
		start = "<!-- gentle-ai:opencode-background-subagents -->"
		end   = "<!-- /gentle-ai:opencode-background-subagents -->"
	)
	trimmed := strings.TrimSpace(content)
	if strings.Count(trimmed, start) != 1 || strings.Count(trimmed, end) != 1 {
		t.Fatalf("background policy marker cardinality = (%d, %d), want (1, 1)", strings.Count(trimmed, start), strings.Count(trimmed, end))
	}
	if !strings.HasPrefix(trimmed, start+"\n") || !strings.HasSuffix(trimmed, "\n"+end) {
		t.Fatalf("background policy markers are not balanced around the complete asset")
	}
}

// TestOpenCodeReviewTransportPluginContract pins the adapter-minimality
// boundary: the plugin correlates one host Task with one Go process, while Go
// owns all prompt, schema, admission, and capture semantics.
func TestOpenCodeReviewTransportPluginContract(t *testing.T) {
	source, err := Read("opencode/plugins/opencode-review-transport.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`gentle-ai.provider-transport/v1`, `"review", "opencode-transport"`, `RELAY_REGISTRY_KEY`, `reviewRelayRegistry()`, `output.args.prompt = (await relay.prompt).prompt`, `output.output = await registration.relay.complete(output.output)`, `"tool.execute.before"`, `"tool.execute.after"`,
		// A refused relay start must fail the Task loudly and never launch an
		// unbound child: the before hook poisons the Task prompt and the after
		// hook replaces child output with the typed refusal, so a host runtime
		// that swallows hook errors still cannot deliver an unbound child's
		// prose as a reviewer completion.
		`opencode_review_transport_relay_refused`, `refused.set(key, reason)`, `output.args.prompt = relayRefusedPrompt(reason)`, `output.output = relayRefusedOutput(refusal)`,
		// Issue #3049 binary handshake: the plugin probes PATH for gentle-ai
		// before spawning the relay child and refuses with two typed codes
		// that route through the same refused-prompt / refused-output
		// machinery so a refused handshake still fails the Task loudly.
		`opencode_review_transport_binary_skew`, `opencode_review_transport_binary_unavailable`, `MIN_GENTLE_AI_VERSION`} {
		if !strings.Contains(source, want) {
			t.Fatalf("transport plugin missing %q", want)
		}
	}
	for _, forbidden := range []string{"GENTLE_AI_REVIEW_BINDING", "repository_context", "review lens-context", "capture-result", "preserve-result", "opencode_runtime_provenance", "JSON.parse(output.output)", "writeFile", "link(", "chmod("} {
		if strings.Contains(source, forbidden) {
			t.Fatalf("transport plugin retains Go-owned behavior %q", forbidden)
		}
	}
}

// TestModelVariantsPluginContract verifies the embedded model-variants.ts
// plugin keeps the contract enforced by PR #440 review: atomic write via
// tmp+rename, always-write semantics (no early return on empty variants),
// and visible error logging instead of silent failure.
func TestModelVariantsPluginContract(t *testing.T) {
	source, err := Read("opencode/plugins/model-variants.ts")
	if err != nil {
		t.Fatalf("Read(model-variants.ts) error = %v", err)
	}
	src := string(source)

	// Atomic write: must import rename and write to a .tmp file before renaming.
	if !strings.Contains(src, "rename") {
		t.Errorf("model-variants.ts must use rename() for atomic write")
	}
	if !strings.Contains(src, ".tmp") {
		t.Errorf("model-variants.ts must write to a .tmp file before rename()")
	}

	// Always-write semantics: the cache must be written unconditionally so an
	// empty variants object overwrites a stale cache from a previous run.
	// Reject any guard on `Object.keys(variants).length` that could short-circuit
	// the write path.
	if strings.Contains(src, "Object.keys(variants).length") {
		t.Errorf("model-variants.ts must not gate the write on variants length (allows stale cache to survive)")
	}
	if !strings.Contains(src, "JSON.stringify(variants") {
		t.Errorf("model-variants.ts must serialize the variants object — even when empty — to overwrite stale cache")
	}

	// Errors must be logged, not swallowed silently.
	if strings.Contains(src, "} catch {") {
		t.Errorf("model-variants.ts must not have a parameterless `catch {}` block (silences ENOSPC/EACCES)")
	}
	if !strings.Contains(src, "console.error") {
		t.Errorf("model-variants.ts must log errors via console.error so users see failures")
	}

	// Per-invocation tmp path: OpenCode loads the plugin twice within the
	// same process when started with `--port`. Both loads share the same
	// PID, so a fixed `.tmp` name races with itself and the second rename()
	// fails with ENOENT. The tmp name must include a per-invocation random
	// suffix (randomBytes) to be unique across both loads, and it must be
	// constructed from cacheDir plus the cache basename so this invocation can
	// track and clean only its own temp file if the write path fails.
	for _, want := range []string{
		`const MODEL_VARIANTS_CACHE_FILE = "model-variants.json"`,
		"const finalPath = path.join(cacheDir, MODEL_VARIANTS_CACHE_FILE)",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("model-variants.ts missing constant-based cache path contract %q", want)
		}
	}
	tmpPathPattern := regexp.MustCompile("tmpPath\\s*=\\s*path\\.join\\(\\s*cacheDir\\s*,\\s*`\\$\\{\\s*MODEL_VARIANTS_CACHE_FILE\\s*\\}\\.\\$\\{\\s*randomBytes\\([^)]*\\)\\s*\\.\\s*toString\\(\\s*[\"']hex[\"']\\s*\\)\\s*\\}\\.tmp`\\s*\\)")
	if !tmpPathPattern.MatchString(src) {
		t.Errorf("model-variants.ts tmp path must use path.join(cacheDir, randomized basename) to be unique across plugin double-loads within the same process")
	}

	// Own-temp cleanup: this randomized temp path has not shipped yet, so there
	// are no previous randomized orphan files to scan at startup. The plugin
	// should only best-effort remove the temp file created by this invocation
	// when it still exists after failure; after rename, the temp file is consumed.
	for _, want := range []string{
		"finally",
		"removeOwnTempFile(tmpPath)",
		"await rm(tmpPath, { force: true })",
		"tmpPath = undefined",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("model-variants.ts missing own-temp cleanup contract %q", want)
		}
	}
	for _, forbidden := range []string{
		"removeStaleModelVariantsTempFiles",
		"STALE_TEMP_FILE_AGE_MS",
		"mtimeMs",
		"Date.now()",
	} {
		if strings.Contains(src, forbidden) {
			t.Errorf("model-variants.ts must not use stale temp cleanup by age; found %q", forbidden)
		}
	}
	if strings.Contains(src, "setTimeout") {
		t.Errorf("model-variants.ts must not use setTimeout for temp cleanup")
	}
}

func TestSkillRegistryPluginContract(t *testing.T) {
	source, err := Read("opencode/plugins/skill-registry.ts")
	if err != nil {
		t.Fatalf("Read(skill-registry.ts) error = %v", err)
	}
	src := string(source)

	for _, want := range []string{
		"execFile",
		"skill-registry",
		"refresh",
		"--quiet",
		"--no-gitignore",
		"--cwd",
		"input.directory",
		"input.worktree",
		"timeout: 30_000",
		"console.error",
		// Non-project guard: a fresh OpenCode directory can resolve to "/" or
		// another non-project location; the plugin must skip silently instead
		// of spawning a refresh that pollutes or fails at startup (#skill-registry-root-guard).
		"isProjectRoot",
		"homedir()",
		".git",
		".atl",
		"console.error",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("skill-registry.ts missing %q", want)
		}
	}
	// stdout belongs to OpenCode commands whose output gentle-ai parses
	// (`opencode models --verbose`); plugin logging must stay on stderr.
	for _, forbidden := range []string{"console.info", "console.log"} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("skill-registry.ts must not log to stdout via %q", forbidden)
		}
	}
	if strings.Contains(src, "exec(") {
		t.Fatal("skill-registry.ts must use execFile, not shell exec")
	}
	if guardIdx, spawnIdx := strings.Index(src, "isProjectRoot"), strings.Index(src, "execFileAsync("); guardIdx == -1 || spawnIdx == -1 || guardIdx >= spawnIdx {
		t.Fatalf("skill-registry.ts must guard before spawning; isProjectRoot@%d execFileAsync(@%d", guardIdx, spawnIdx)
	}
	worktreeIdx := strings.Index(src, "input.worktree")
	directoryIdx := strings.Index(src, "input.directory")
	if worktreeIdx == -1 || directoryIdx == -1 {
		t.Fatal("skill-registry.ts must contain both input.worktree and input.directory")
	}
	if worktreeIdx >= directoryIdx {
		t.Errorf("skill-registry.ts must use input.worktree before input.directory; got worktree@%d >= directory@%d", worktreeIdx, directoryIdx)
	}
}

func TestClaudeEmbeddedAssetLayout(t *testing.T) {
	entries, err := FS.ReadDir("claude")
	if err != nil {
		t.Fatalf("ReadDir(claude) error = %v", err)
	}

	seen := map[string]bool{}
	for _, entry := range entries {
		seen[entry.Name()] = true
	}

	for _, name := range []string{"agents", "persona-gentleman.md", "orchestrator.md"} {
		if !seen[name] {
			t.Fatalf("claude embedded assets missing %q", name)
		}
	}
	// engram-protocol.md moved to the canonical engram/protocol.md asset
	// (design.md Decision 3) — it MUST NOT ship a stale duplicate under claude/.
	if seen["engram-protocol.md"] {
		t.Fatal("claude embedded assets must not ship a stale engram-protocol.md — content now lives in engram/protocol.md")
	}

	if seen["commands"] {
		t.Fatal("claude embedded assets still ship retired SDD commands")
	}

	agentEntries, err := FS.ReadDir("claude/agents")
	if err != nil {
		t.Fatalf("ReadDir(claude/agents) error = %v", err)
	}
	if len(agentEntries) != 8 {
		t.Fatalf("claude agents count = %d, want 8 retained review/Judgment Day agents", len(agentEntries))
	}
}

// TestEngramEmbeddedAssetLayout verifies the canonical protocol asset
// directory introduced by the consolidation (design.md Decision 3).
func TestEngramEmbeddedAssetLayout(t *testing.T) {
	entries, err := FS.ReadDir("engram")
	if err != nil {
		t.Fatalf("ReadDir(engram) error = %v", err)
	}

	seen := map[string]bool{}
	for _, entry := range entries {
		seen[entry.Name()] = true
	}

	if !seen["protocol.md"] {
		t.Fatal("engram embedded assets missing \"protocol.md\"")
	}
}

func TestFourRReviewAgentAssets(t *testing.T) {
	reviewAgents := []string{"review-risk", "review-readability", "review-reliability", "review-resilience"}
	nativeDirs := []string{"claude/agents", "cursor/agents", "kiro/agents"}
	agentRules := map[string][]string{
		"review-risk": {
			"Rule sources: ai-course-2 slides",
			"Flag when secrets, tokens, API keys, JWT secrets, or DB URLs are hardcoded",
			"Block when authz is enforced only in the frontend",
			"Do not flag when React default escaping is used",
		},
		"review-readability": {
			"Rule sources: ai-course-2 slides",
			"Flag magic numbers that should be named constants",
			"Flag long parameter lists that should be parameter objects",
			"Do not flag a small helper or inline constant",
		},
		"review-reliability": {
			"Rule sources: ai-course-2 slides",
			"Block behavior changes without tests that assert externally visible contract",
			"Block when CI can pass with `test.only`",
			"Do not flag intentional reliance on built-in async waiting/trace visibility",
		},
		"review-resilience": {
			"Rule sources: ai-course-2 slides",
			"Flag failures with no fallback, retry, or graceful-degradation path",
			"prod error rate > 1% investigate, > 2% emergency, > 5% all hands",
			"Do not flag explicitly low-impact expected issues",
		},
	}

	for _, dir := range nativeDirs {
		for _, agent := range reviewAgents {
			content := MustRead(dir + "/" + agent + ".md")
			for _, want := range []string{"read-only reviewer", "severity: BLOCKER | CRITICAL | WARNING | SUGGESTION", "If clean, return an empty `findings` array and a non-empty `evidence` array."} {
				if !strings.Contains(content, want) {
					t.Fatalf("%s/%s.md missing %q", dir, agent, want)
				}
			}
			for _, want := range agentRules[agent] {
				if !strings.Contains(content, want) {
					t.Fatalf("%s/%s.md missing concrete 4R rule %q", dir, agent, want)
				}
			}
		}
	}

	for _, agent := range reviewAgents {
		md := MustRead("kimi/agents/" + agent + ".md")
		yaml := MustRead("kimi/agents/" + agent + ".yaml")
		if !strings.Contains(md, "name: "+agent+"\n") || !strings.Contains(yaml, "system_prompt_path: ./"+agent+".md") {
			t.Fatalf("kimi review agent %s missing frontmatter name or YAML binding", agent)
		}
	}

	// OpenCode reviews use the retained transport plugin rather than an SDD
	// overlay. TestOpenCodeReviewTransportPluginContract pins that route.
}

func TestRetiredSDDLedgerGuidanceAbsentFromDistributedAssets(t *testing.T) {
	paths := []string{"skills/work-unit-commits/SKILL.md"}
	for _, lens := range []string{"risk", "readability", "reliability", "resilience"} {
		path := "kimi/agents/review-" + lens + ".md"
		paths = append(paths, path)
		content := MustRead(path)
		if !strings.HasPrefix(content, "---\nname: review-"+lens+"\n") ||
			!strings.Contains(content, "\nmodel: inherit\nreadonly: true\nbackground: false\n---\n") {
			t.Errorf("%s lost its native lens frontmatter", path)
		}
		if !strings.Contains(content, "native") {
			t.Errorf("%s does not describe native rendering", path)
		}
	}
	for _, path := range paths {
		content := strings.ToLower(MustRead(path))
		for _, retired := range []string{"sdd-tasks", "sdd relationship", "review ledger contract", "openspec/changes/", "sdd/{change-name}/review-ledger"} {
			if strings.Contains(content, retired) {
				t.Errorf("%s retains retired guidance %q", path, retired)
			}
		}
	}
	skill := MustRead("skills/work-unit-commits/SKILL.md")
	for _, retained := range []string{"## PR Relationship", "## ODD Relationship", "400", "Budget is not code-golf"} {
		if !strings.Contains(skill, retained) {
			t.Errorf("work-unit skill lost %q", retained)
		}
	}
}

func TestOpenCodeODDOrchestratorDoesNotOwnSessionPreflight(t *testing.T) {
	content := MustRead("opencode/orchestrator.md")
	for _, retired := range []string{
		"### SDD Session Preflight (HARD GATE)", "Before executing ANY SDD command or natural-language SDD request",
		"Use the `question` tool for SDD Session Preflight", "all four preflight groups in one single `question` tool call",
		"four localized groups in this order", "Review: 400 lines, 800 lines, Other",
		"Interactive -> `interactive`", "OpenSpec -> `openspec`", "Ask me -> `ask-on-risk`",
		"User-facing preflight question format:", "Map answers to canonical values", "A1", "A2", "B1", "C1", "D1",
	} {
		if strings.Contains(content, retired) {
			t.Fatalf("raw opencode/sdd-orchestrator.md still owns retired preflight content %q", retired)
		}
	}
}

func TestOpenCodeODDOrchestratorDelegationVisibility(t *testing.T) {
	content := MustRead("opencode/orchestrator.md")

	for _, required := range []string{
		"<!-- gentle-ai:opencode-desktop-delegation-progress -->",
		"#### Delegation Visibility (OpenCode Desktop)",
		"For every native subagent launch",
		"assistant-visible status line immediately before the call",
		"When the call returns",
		"⏳ Delegating {phase} to {agent}...",
		"✅ {agent} completed — {status}",
		"⚠️ {agent} returned {status} — {short reason}",
		"15 tokens or fewer",
		"25 tokens or fewer",
		"executor prompts",
		"<!-- /gentle-ai:opencode-desktop-delegation-progress -->",
	} {
		if !strings.Contains(content, required) {
			t.Fatalf("opencode/sdd-orchestrator.md missing delegation visibility wording %q", required)
		}
	}

	if !strings.Contains(content, "#### Delegation Visibility (OpenCode Desktop)") {
		t.Fatal("OpenCode delegation visibility is missing")
	}
}

func TestOpenCodeODDOrchestratorPreflightDoesNotUseVisibleCodesOrCanonicalUIValues(t *testing.T) {
	content := MustRead("opencode/orchestrator.md")
	if start := strings.Index(content, "User-facing preflight question format:"); start >= 0 {
		t.Fatalf("raw opencode/sdd-orchestrator.md still owns preflight UI at %d", start)
	}
	if end := strings.Index(content, "Map answers to canonical values"); end >= 0 {
		t.Fatalf("raw opencode/sdd-orchestrator.md still owns preflight mappings at %d", end)
	}
	for _, forbidden := range []string{"A1", "A2", "B1", "C1", "D1", "Interactive -> `interactive`", "OpenSpec -> `openspec`", "Ask me -> `ask-on-risk`"} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("raw opencode/sdd-orchestrator.md still owns preflight content %q", forbidden)
		}
	}
}

func TestPlatformNativeODDOrchestratorsAvoidOpenCodePersistenceClaims(t *testing.T) {
	tests := []struct {
		path     string
		required []string
	}{
		{path: "kimi/orchestrator.md", required: []string{"multiagent:Task", "bounded general worker"}},
		{path: "kiro/orchestrator.md", required: []string{"native subagents", "bounded ODD work"}},
		{path: "windsurf/orchestrator.md", required: []string{"solo-agent", "There are no sub-agents", "bounded ODD work"}},
		{path: "antigravity/orchestrator.md", required: []string{"define_subagent", "invoke_subagent", "bounded ODD work"}},
	}

	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			content := MustRead(tc.path)

			for _, required := range tc.required {
				if !strings.Contains(content, required) {
					t.Fatalf("%s missing platform-native wording %q", tc.path, required)
				}
			}

			for _, forbidden := range []string{
				"OpenCode's background-agent plugin",
				"OpenCode plugin-backed persistence",
				"plugin-backed persisted background delegation",
				"background task storage",
				"delegate to `sdd-init` sub-agent",
			} {
				if strings.Contains(content, forbidden) {
					t.Fatalf("%s must not imply inaccurate OpenCode/subagent semantics via %q", tc.path, forbidden)
				}
			}
		})
	}
}

func TestGentlemanLanguageInstructionsDoNotBiasEnglishSessions(t *testing.T) {
	// Claude and Kimi have an active output-style channel — their persona
	// section is a residual and no longer carries language content on its
	// own; the guardrail contract must be evaluated over the COMBINED
	// persona-residual + output-style channel (design.md Decision 1;
	// spec.md "Generic Neutral Asset Parity" applies the same combined-channel
	// principle to Gentleman here).
	personaPaths := []struct {
		path           string
		combineWith    string // "" when the persona file alone still carries language content
		languagePhrase string // exact per-path phrase asserting the "match current language" guardrail
	}{
		// Claude/Kimi no longer carry "REPLY ONLY" in the persona residual —
		// their combined channel exposes the output style's own Language
		// Rules opener instead (JD-019).
		{path: "claude/persona-gentleman.md", combineWith: "claude/output-style-gentleman.md", languagePhrase: "Always match the user's current language in your reply."},
		{path: "generic/persona-gentleman.md", languagePhrase: "Match the user's current language in your REPLY ONLY"},
		{path: "kiro/persona-gentleman.md", languagePhrase: "Match the user's current language in your REPLY ONLY"},
		{path: "kimi/persona-gentleman.md", combineWith: "kimi/output-style-gentleman.md", languagePhrase: "Always match the user's current language in your reply."},
		{path: "opencode/persona-gentleman.md", languagePhrase: "Match the user's current language in your REPLY ONLY"},
	}

	for _, tc := range personaPaths {
		t.Run(tc.path, func(t *testing.T) {
			content := MustRead(tc.path)
			if tc.combineWith != "" {
				content += "\n" + MustRead(tc.combineWith)
			}

			for _, banned := range []string{
				`Say "déjame verificar"`,
				`Spanish input → Rioplatense Spanish (voseo):`,
				`English input → same warm energy:`,
			} {
				if strings.Contains(content, banned) {
					t.Fatalf("%s (combined=%q) still contains language-biasing phrase %q", tc.path, tc.combineWith, banned)
				}
			}

			for _, required := range []string{
				tc.languagePhrase,
				"Do not switch languages unless the user does, asks you to, or you are quoting/translating content.",
				"keep the full reply in natural English with the same warm energy",
			} {
				if !strings.Contains(content, required) {
					t.Fatalf("%s (combined=%q) missing language guardrail %q", tc.path, tc.combineWith, required)
				}
			}
		})
	}

	for _, path := range []string{
		"claude/output-style-gentleman.md",
		"kimi/output-style-gentleman.md",
	} {
		t.Run(path, func(t *testing.T) {
			content := MustRead(path)

			for _, banned := range []string{
				"### Spanish Input → Rioplatense Spanish (voseo)",
				`Use naturally: "Bien"`,
				`Use naturally: "Here's the thing"`,
			} {
				if strings.Contains(content, banned) {
					t.Fatalf("%s still contains drift-prone style example %q", path, banned)
				}
			}

			for _, required := range []string{
				"Always match the user's current language",
				"Do not drift into another language because of persona wording, examples, or stylistic momentum.",
				// Decision 4/JD-013: merged bullet replaces the old verbatim wording.
				"keep the full reply in natural English with the same warm energy",
			} {
				if !strings.Contains(content, required) {
					t.Fatalf("%s missing output-style guardrail %q", path, required)
				}
			}
		})
	}

	for _, path := range allODDOrchestratorAssetPaths(t) {
		t.Run(path, func(t *testing.T) {
			if strings.Contains(MustRead(path), "haceme un SDD para X") {
				t.Fatalf("%s still contains a Spanish example that biases English sessions", path)
			}
		})
	}

	// The canonical engram protocol asset must not ship Spanish trigger
	// examples that bias English sessions into Spanish replies (same
	// mechanism as #341 / #350). Since design.md Decision 3 consolidated the
	// former claude/engram-protocol.md and codex/engram-instructions.md into
	// one canonical source, a single check now covers both surfaces.
	for _, path := range []string{
		"engram/protocol.md",
	} {
		t.Run(path, func(t *testing.T) {
			content := MustRead(path)

			for _, banned := range []string{
				`"recordar"`,
				`"listo"`,
				`"acordate"`,
				`"qué hicimos"`,
			} {
				if strings.Contains(content, banned) {
					t.Fatalf("%s still contains Spanish trigger phrase %q that biases English sessions", path, banned)
				}
			}
		})
	}

	for _, path := range []string{
		"engram/protocol.md",
		"skills/_shared/engram-convention.md",
	} {
		t.Run(path+"/lifecycle", func(t *testing.T) {
			content := MustRead(path)

			required := []string{
				"when Engram exposes lifecycle metadata/tooling",
				"At session start or before architecture-sensitive work",
				"mem_review",
				"action `list`",
				"current project",
				"If `mem_review` is unavailable, do not fail the task",
				"Continue with normal `mem_context`/`mem_search`",
				"still apply lifecycle metadata from any returned observations when present",
				"active memories may be used normally",
				"needs_review",
				"stale context",
				"verify it against current evidence before relying on it",
				"Do NOT call `mem_review` with action `mark_reviewed` automatically",
				"Only call `mark_reviewed` after explicit user confirmation or through a dedicated memory maintenance command",
			}
			for _, want := range required {
				if !strings.Contains(content, want) && !strings.Contains(normalizedWords(content), normalizedWords(want)) {
					t.Fatalf("%s missing memory lifecycle rule %q", path, want)
				}
			}
		})
	}
}

func TestClaudeManagedOutputStylesAnchorReplyLanguageToLatestUserRequest(t *testing.T) {
	tests := []struct {
		path              string
		artifactContracts []string
	}{
		{
			path: "claude/output-style-gentleman.md",
			artifactContracts: []string{
				"Default to English. UI labels, comments, identifiers, and copy are in English",
				"The persona styles HOW YOU TALK, not WHAT YOU BUILD.",
			},
		},
		{
			path: "claude/output-style-neutral.md",
			artifactContracts: []string{
				"This output style governs direct replies to the user only.",
				"Generated technical artifacts default to English",
			},
		},
	}

	languageGuardrails := []string{
		"Determine the reply language from the latest actual user request",
		"not from Engram or memory context, repository/project language, tool output, previous assistant turns",
		"For mixed-language prompts, use the dominant language of the user's direct request.",
		"Quoted text, filenames, project names, isolated borrowed words",
		`phrases like "the Spanish part" do not switch the reply language by themselves.`,
		"If the selected reply language is English, every part of the direct reply must be English: greetings, interjections, acknowledgements, transition phrases, and the first sentence.",
		"Do not use Hola, dale, listo, Spanish punctuation, or other Spanish fragments.",
		"Prompts starting with or dominated by hi, hello, hey, or similar English greetings are English prompts unless the user explicitly asks for another language.",
	}

	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			content := MustRead(tc.path)

			for _, required := range languageGuardrails {
				if !strings.Contains(content, required) {
					t.Fatalf("%s missing language-drift guardrail %q", tc.path, required)
				}
			}

			for _, required := range tc.artifactContracts {
				if !strings.Contains(content, required) {
					t.Fatalf("%s lost artifact-language contract %q", tc.path, required)
				}
			}
		})
	}
}

func TestClaudeGentlemanPersonaPreventsEnglishGreetingCodeSwitching(t *testing.T) {
	// Claude's persona section is a residual (Decision 1) — the code-switching
	// guardrail contract now lives in the output style; evaluate the combined
	// channel, not the persona file in isolation.
	content := MustRead("claude/persona-gentleman.md") + "\n" + MustRead("claude/output-style-gentleman.md")

	for _, required := range []string{
		"If the selected reply language is English, every part of the direct reply must be English: greetings, interjections, acknowledgements, transition phrases, and the first sentence.",
		"Do not use Hola, dale, listo, Spanish punctuation, or other Spanish fragments.",
		"Prompts starting with or dominated by hi, hello, hey, or similar English greetings are English prompts unless the user explicitly asks for another language.",
		"Do not switch languages unless the user does, asks you to, or you are quoting/translating content.",
	} {
		if !strings.Contains(content, required) {
			t.Fatalf("claude/persona-gentleman.md missing code-switching guardrail %q", required)
		}
	}
}

// personaAssets lists every persona file injected into a host's system prompt.
var personaAssets = []string{
	"claude/persona-gentleman.md", "claude/persona-neutral-residual.md",
	"generic/persona-gentleman.md", "generic/persona-neutral.md",
	"hermes/persona-gentleman.md", "hermes/persona-neutral.md",
	"kimi/persona-gentleman.md", "kimi/persona-neutral-residual.md",
	"kiro/persona-gentleman.md", "opencode/persona-gentleman.md",
}

// TestPersonasContainContextualSkillLoadingDirective verifies that every
// persona carries the contextual skill loading directive its host can follow
// (#6437): Claude names its `Skill` tool, Hermes its own skills directory, and
// the rest share one text that does not assume a skill list, a native skill
// tool, or that the list is complete.
func TestPersonasContainContextualSkillLoadingDirective(t *testing.T) {
	const shared = "If your runtime lists its installed skills (for example in an `<available_skills>` block), start from that list; it may not include every project skill. Before replying, check whether the request matches a skill; if it does, load it before generating your reply, because the skill carries instructions the reply depends on: use a native skill tool if one lists it, otherwise read the matching SKILL.md with your agent's read mechanism."
	for _, path := range personaAssets {
		t.Run(path, func(t *testing.T) {
			content := MustRead(path)
			heading, required := "## Contextual Skill Loading (MANDATORY)", []string{shared}
			switch {
			case strings.HasPrefix(path, "claude/"):
				required = []string{
					"The `Skill` tool lists the skills this session can invoke.",
					"invoke it with the built-in `Skill` tool before generating your reply, because the skill carries instructions the reply depends on.",
					"A skill indexed in the project's skill registry but missing from that list cannot be invoked with the tool: read its SKILL.md by path.",
				}
			case strings.HasPrefix(path, "hermes/"):
				required = []string{"`~/.hermes/skills/`", "because the skill carries instructions the reply depends on"}
				if path == "hermes/persona-neutral.md" {
					heading = "## Contextual Skill Loading for Hermes"
				}
			}
			flat := strings.Join(strings.Fields(content), " ")
			for _, want := range append(required, heading, "Multiple skills can apply at once.") {
				if !strings.Contains(flat, want) {
					t.Errorf("%s missing %q", path, want)
				}
			}
			for _, reject := range []string{
				"## Skills (Auto-load based on context)", "| Context | Read this file |",
				"is authoritative", "discipline failure", "blocking requirement",
			} {
				if strings.Contains(flat, reject) {
					t.Errorf("%s still contains %q", path, reject)
				}
			}
			if !strings.HasPrefix(path, "claude/") && strings.Contains(flat, "`Skill` tool") {
				t.Errorf("%s names the `Skill` tool its host lacks", path)
			}
		})
	}
}

// TestPersonasStateTheQuestionRuleOnce: one question rule per persona, and the
// "one question" limit leaves room for the grouped decisions the orchestrator
// allows (#6437).
func TestPersonasStateTheQuestionRuleOnce(t *testing.T) {
	const batching = "Independent ordinary decisions may be batched when the interface supports it."
	const rule = "- Ask at most one question at a time. After asking it, STOP and wait; never continue or assume answers. " + batching + "\n"
	const waitOnly = "- When asking a question, STOP and wait for response. Never continue or assume answers.\n"
	for _, path := range personaAssets {
		content := MustRead(path)
		want, reject := rule, waitOnly
		if path == "kimi/persona-gentleman.md" || path == "kiro/persona-gentleman.md" {
			want, reject = waitOnly, rule
		}
		if strings.Count(content, want) != 1 || strings.Contains(content, reject) {
			t.Errorf("%s does not state exactly one question rule %q", path, want)
		}
	}
	for path, bullet := range map[string]string{
		"claude/output-style-gentleman.md": "- Ask one question at a time, then STOP.",
		"kimi/output-style-gentleman.md":   "- Ask one question at a time, then STOP.",
		"claude/output-style-neutral.md":   "- Ask at most one question at a time, then STOP and wait.",
		"kimi/output-style-neutral.md":     "- Ask at most one question at a time, then STOP and wait.",
	} {
		if !strings.Contains(MustRead(path), bullet+" "+batching+"\n") {
			t.Errorf("%s does not allow batching independent decisions", path)
		}
	}
}

// TestInstalledSkillTextNamesOnlyWhatShips keeps stale names, internal files,
// and issue references out of installed skill text (#6437).
func TestInstalledSkillTextNamesOnlyWhatShips(t *testing.T) {
	err := fs.WalkDir(FS, "skills", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		for _, stale := range []string{"`pr-review`", "**pr-review", "backlog-triage"} {
			if strings.Contains(MustRead(path), stale) {
				t.Errorf("%s names %q, which gentle-ai does not ship", path, stale)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	readme := MustRead("skills/_shared/README.md")
	for _, reject := range []string{"odd-orchestrator-sections.md", "every embedded reference"} {
		if strings.Contains(readme, reject) {
			t.Errorf("_shared/README.md describes the uninstalled source through %q", reject)
		}
	}
	if !strings.Contains(readme, "rendered for the runtime it is installed in") {
		t.Error("_shared/README.md does not say the review contract is rendered per runtime")
	}
	if strings.Contains(MustRead("skills/_shared/review-ledger-contract.md"), "#5638") {
		t.Error("the review contract cites an issue number")
	}
	resolver := MustRead("skills/_shared/skill-resolver.md")
	for _, want := range []string{"- `paths-invalid` —", "except Judgment Day judges"} {
		if !strings.Contains(resolver, want) {
			t.Errorf("skill-resolver.md is missing %q", want)
		}
	}
	if !strings.Contains(MustRead("skills/_shared/odd-orchestrator-sections.md"), "- `paths-invalid`: ") {
		t.Error("the orchestrator's skill_resolution list is missing `paths-invalid`")
	}
	if strings.Contains(MustRead("skills/systemic-issue-triage/SKILL.md"), "13 states became 5") {
		t.Error("systemic-issue-triage still tells its own history")
	}
}

// TestMustReadPanicsOnMissingFile verifies that MustRead panics for a
// nonexistent file, confirming the safety mechanism works.
func TestMustReadPanicsOnMissingFile(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("MustRead() did not panic for missing file")
		}
	}()

	MustRead("nonexistent/file.md")
}

// TestEmbeddedAssetCount verifies we have the expected number of embedded files.
// This catches accidental deletions of asset files.
func TestEmbeddedAssetCount(t *testing.T) {
	// Count skill files.
	entries, err := FS.ReadDir("skills")
	if err != nil {
		t.Fatalf("ReadDir(skills) error = %v", err)
	}

	skillDirs := 0
	for _, entry := range entries {
		if entry.IsDir() {
			skillDirs++
		}
	}

	// Only retained skills with embedded files count; deleted SDD directories
	// contain no embedded assets.
	if skillDirs != 16 {
		t.Fatalf("expected 16 retained skill directories, got %d", skillDirs)
	}

	// Verify each skill directory has a SKILL.md.
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if entry.Name() == "_shared" {
			for _, sharedFile := range []string{"README.md", "persistence-contract.md", "engram-convention.md", "odd-orchestrator-sections.md", "review-ledger-contract.md", "review-ledger-contract-pi.md", "research-lifecycle.md", "skill-resolver.md"} {
				sharedPath := "skills/_shared/" + sharedFile
				if _, err := Read(sharedPath); err != nil {
					t.Fatalf("shared directory missing %q: %v", sharedFile, err)
				}
			}
			continue
		}
		skillPath := "skills/" + entry.Name() + "/SKILL.md"
		if _, err := Read(skillPath); err != nil {
			t.Fatalf("skill directory %q missing SKILL.md: %v", entry.Name(), err)
		}
	}
}

// TestCommandsDoNotUseEchoNPwd guards against the nested-subshell pattern
// `echo -n "$(pwd)"` (and the basename variant) in retained command assets.
// The Claude SDD command directory was removed; OpenCode commands remain.
func TestCommandsDoNotUseEchoNPwd(t *testing.T) {
	forbidden := `echo -n "$(pwd)"`

	for _, dir := range []string{"opencode/commands"} {
		entries, err := FS.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s) error = %v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			path := dir + "/" + entry.Name()
			content := MustRead(path)
			if strings.Contains(content, forbidden) {
				t.Errorf("%s contains banned pattern %q — use a safer detection mechanism instead", path, forbidden)
			}
		}
	}
}

// TestOpenCodeCommandsDetectWorkspaceAgentSide guards against parse-time shell
// interpolation for the working directory in OpenCode command files. In
// OpenCode Desktop (Electron), patterns like !pwd and !basename $(pwd) evaluate
// against the Electron app data directory rather than the project workspace
// (issue #74). Command files must instruct the agent to detect the workspace
// via its bash tool (e.g. git rev-parse --show-toplevel) and treat that
// returned path as authoritative.
func TestOpenCodeCommandsDetectWorkspaceAgentSide(t *testing.T) {
	forbiddenPatterns := []string{
		"!`pwd`",
		"!`basename \"$(pwd)\"`",
	}
	const requiredHint = "git rev-parse --show-toplevel"

	entries, err := FS.ReadDir("opencode/commands")
	if err != nil {
		t.Fatalf("ReadDir(opencode/commands) error = %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		path := "opencode/commands/" + entry.Name()
		content := MustRead(path)
		for _, pat := range forbiddenPatterns {
			if strings.Contains(content, pat) {
				t.Errorf("%s contains banned shell interpolation %q — detect the workspace via the agent's bash tool instead (see #74)", path, pat)
			}
		}
		if strings.Contains(content, "Working directory:") && !strings.Contains(content, requiredHint) {
			t.Errorf("%s mentions \"Working directory:\" without the agent-side detection hint %q (see #74)", path, requiredHint)
		}
	}
}

func TestODDOrchestratorsDoNotRequireRetiredRuntimeAttempts(t *testing.T) {
	for _, path := range allODDOrchestratorAssetPaths(t) {
		content := MustRead(path)
		for _, retired := range []string{"sdd-attempt acquire", "sdd-attempt settle", "Native Runtime Attempt Authority"} {
			if strings.Contains(content, retired) {
				t.Errorf("%s retains %q", path, retired)
			}
		}
	}
}

func TestODDOrchestratorsProjectNativeCheckingWithoutPromptOwnedLenses(t *testing.T) {
	for _, path := range allODDOrchestratorAssetPaths(t) {
		content := MustRead(path)
		section := markdownSection(content, "#### Native Checking Contract")
		if section == "" {
			t.Fatalf("%s missing Native Checking Contract", path)
		}
		for _, required := range []string{
			"Native RAR owns verification applicability",
			"bounded zero/one/four-lens plan",
			"never select lenses or author PASS",
			"passive ordinary document or image",
			"structural readback",
			"trivial passive documentation-only edit",
			"structural readback is the complete proportional check",
			"do not open a separate semantic-verification or heavy review ceremony",
			"applicable verifier is unavailable",
			"preserve the typed unavailable result",
			"never invent PASS, retry indefinitely, or escalate into extra ceremony",
			"A failed check is diagnosed, fixed and rerun within its limits. An applicable quick check runs once.",
			"Long or very-long work gets one cost/side-effect forecast",
			// harness-continuity S3: continuity and missing proof are stated
			// once, in the ODD Close; checking points at it and never keeps a
			// generic decision license.
			"Continuity and missing proof follow the ODD Close (step 7).",
			"Functional proof and adversarial review both project as **Checking**",
			"One immutable candidate permits at most one scoped correction; further corrections follow **Correction bounds**.",
			"never reopen review for unchanged content",
		} {
			if !strings.Contains(section, required) {
				t.Fatalf("%s native checking contract missing %q", path, required)
			}
		}
		if strings.Contains(section, "**Needs your decision**") {
			t.Fatalf("%s native checking contract keeps the retired generic decision license", path)
		}
		for _, retired := range []string{
			"Review Lens Selection", "review-risk", "review-readability",
			"review-reliability", "review-resilience", "loop-until-dry",
		} {
			if strings.Contains(content, retired) {
				t.Fatalf("%s retained prompt-owned review mechanism %q", path, retired)
			}
		}
	}
}

func markdownSection(content, heading string) string {
	start := strings.Index(content, heading)
	if start == -1 {
		return ""
	}
	section := content[start:]
	end := len(section)
	for _, levelHeading := range []string{"\n#### ", "\n### ", "\n## "} {
		if next := strings.Index(section[len(heading):], levelHeading); next != -1 {
			end = min(end, len(heading)+next)
		}
	}
	return section[:end]
}

func TestODDOrchestratorAssetsScopedToParent(t *testing.T) {
	for _, assetPath := range allODDOrchestratorAssetPaths(t) {
		t.Run(assetPath, func(t *testing.T) {
			content := MustRead(assetPath)
			if !strings.Contains(content, "Bind this to") || !strings.Contains(content, "Do NOT apply it to") {
				t.Fatalf("%s must scope its orchestrator instructions away from workers", assetPath)
			}
		})
	}
}

// Gentleman-Programming/gentle-shell#1731: the worker tests each requested
// rule plus only the touched existing behavior, the verifier probes the spec
// itself in a scratch copy with a fixed severity bar, and both bound
// corrections instead of looping.
func TestOpenCodeGenericAgentsCarryDelegateForReasonDiscipline(t *testing.T) {
	t.Parallel()

	want := map[string][]string{
		"opencode/agents/gentle-ai-worker.md": {
			// S6: RED per requested rule, PRESERVE for touched behavior, no padding, docs.
			"add behavior-level tests for each requested rule",
			"covers the cases the rule itself names",
			"through the public interface",
			"update the help text and docs that describe it",
			"3. PRESERVE",
			"add one test proving its previous behavior still holds; add no other cases",
			"counts as touched when it shares the code you changed",
			"they need no RED run",
			// pain-point-iteration S9 C8: PRESERVE ends with a differential
			// run of the commands sharing the changed code, old vs new.
			"Before finishing, run a differential check: for each existing command that shares the code you changed, run it with the new or changed input (for example a new option passed to a sibling subcommand) against the previous code (a copy of the base commit in a `mktemp -d` scratch directory, never committed as a test; committed tests never read git history or a fixed commit) and against your change, and compare stdout, stderr, and exit code; any difference nobody asked for is a regression to fix and pin with a test.",
			// pain-point-iteration S9 C3: shared state goes through the
			// existing function, keeping its invariants.
			"Before you create or change shared state (a record, list entry, file, or setting that other commands also create or read), find the existing function that already does it and reuse it, keeping every invariant it enforces (ordering, uniqueness, validation, normalization). Never re-implement that step inline with a different shape.",
			"PRESERVE/REFACTOR",
			// Writer self-correction follows progress, not an attempt count.
			"Never repeat the same change or stop because of an attempt count.",
			"Return the failing command and its output, the remaining implementation work, the missing proof, and your diagnosed cause with evidence.",
		},
		"opencode/agents/gentle-ai-verify.md": {
			// S7: read-only scope, spec-derived probes, first-launch scratch copy.
			"Read-only means no edits to the repository or its git state",
			"## Spec-derived probes",
			"Verify the request, not the writer's work",
			"**Own probes.**", "**Invariants.**", "**Interactions.**", "**Build and scope.**", "**Every item.**", "**Durable probes.**",
			"Probe on your first launch",
			"`mktemp -d` under the system temp directory, never inside the workspace",
			"leave no new file in the workspace (check `git status` before and after)",
			"No network, no installs",
			// S7: severity bar.
			"## Severity",
			"reproduce it at the baseline",
			"pre-existing advisory, never a blocker",
			"outside the realistic domain",
			"Silently ignoring an option or value the user passed explicitly, with a success exit, is always a blocker",
			"An unrequested change to the output, error text, or line numbering of a command that existed at the baseline is change-caused and a blocker",
			// S8: the gate bounds correction; a recheck stays scoped.
			"the parent resolves every unmet item before closing, under the gate's **Correction bounds**.",
			"On a recheck, verify only the reported blockers, their direct regressions and, when the parent names a class, every other case of it",
			"never start a new full sweep",
		},
	}
	for path, clauses := range want {
		body := []byte(resolvedAgentContract(t, path))
		for _, clause := range clauses {
			if !strings.Contains(string(body), clause) {
				t.Errorf("%s is missing %q", path, clause)
			}
		}
	}

	// S9: Pi/Node-only scratch details and the retired TRIANGULATE step stay out.
	retired := map[string][]string{
		"opencode/agents/gentle-ai-worker.md": {"TRIANGULATE"},
		"opencode/agents/gentle-ai-verify.md": {"NODE_COMPILE_CACHE", "NO_UPDATE_NOTIFIER", "--reflink"},
	}
	for path, phrases := range retired {
		body := []byte(resolvedAgentContract(t, path))
		for _, phrase := range phrases {
			if strings.Contains(string(body), phrase) {
				t.Errorf("%s still contains %q", path, phrase)
			}
		}
	}
}

// gentle-ai#6067 (PD-50): the worker is the writer the parent delegates for a
// named Writer trigger reason, never for size; the size wording contradicted it.
// The Per-action rule also sends long suites, builds and installs to a fresh
// worker, so the scope names that case too.
func TestOpenCodeWorkerScopeFollowsTheWriterTrigger(t *testing.T) {
	t.Parallel()

	body, err := FS.ReadFile("opencode/agents/gentle-ai-worker.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, clause := range []string{
		"Use this agent only for scoped, bounded work the parent delegates: implementation for a named Writer trigger reason (parallel units or the context backstop) that uses ODD task context, or a parent-authorized per-action command (a long suite, build, or install); never for Judgment Day artifact protocols.",
		"The parent remains the orchestrator and owns user interaction, review, and terminal git actions. Never delegate to another agent.",
	} {
		if !strings.Contains(text, clause) {
			t.Errorf("gentle-ai-worker.md is missing %q", clause)
		}
	}
	if strings.Contains(text, "too large for the parent to execute inline") {
		t.Error("gentle-ai-worker.md still scopes the worker by size")
	}
}

// C7: the worker keeps test scratch and tool caches out of the delivered diff
// and checks `git status --short` before it returns.
func TestOpenCodeWorkerKeepsScratchOutOfTheDiff(t *testing.T) {
	t.Parallel()

	body, err := FS.ReadFile("opencode/agents/gentle-ai-worker.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, clause := range []string{
		"Keep test scratch state (temporary directories, `HOME`, `TMPDIR`, tool caches) outside the worktree in a `mktemp -d` directory.",
		"When it must live inside the worktree, use a path git excludes and remove it through the test's own cleanup before finishing.",
		"Before returning, run `git status --short` and confirm it lists no tool cache or scratch path",
	} {
		if !strings.Contains(string(body), clause) {
			t.Errorf("gentle-ai-worker.md is missing %q", clause)
		}
	}
}

// C7: scratch outside the worktree is cleaned up too. Child safety blocks
// deletion in subagents, so the verifier and the worker never delete: tests
// clean up in teardown and both report exact scratch paths the parent removes.
func TestOpenCodeGenericAgentsRemoveTheirScratchAfterUse(t *testing.T) {
	t.Parallel()

	want := map[string]string{
		"opencode/agents/gentle-ai-verify.md": "Before returning, list every scratch directory you created by exact path in your result so the parent removes it; never delete it yourself.",
		"opencode/agents/gentle-ai-worker.md": "Tests delete the temp directories they create in teardown; name any scratch directory you created outside the worktree in `risks` so the parent removes it.",
	}
	for path, clause := range want {
		body := []byte(resolvedAgentContract(t, path))
		if !strings.Contains(string(body), clause) {
			t.Errorf("%s is missing %q", path, clause)
		}
		if strings.Contains(string(body), "rm -rf") {
			t.Errorf("%s instructs a deletion that child safety blocks", path)
		}
	}
}

// Gentleman-Programming/gentle-shell#1713: the generic workers read the ODD
// feature document as the specification, by reference, instead of a
// paraphrase of the user's request; verify grounds its verdict in each spec.
func TestOpenCodeGenericAgentsReadTheFeatureSpecByReference(t *testing.T) {
	t.Parallel()

	want := map[string][]string{
		"opencode/agents/gentle-ai-worker.md":  {"until `## Log`", "`## Specs` are authoritative over any summary in the handoff", "which `S#` the change covers"},
		"opencode/agents/gentle-ai-verify.md":  {"execute only exact test, build, lint, or spec example commands explicitly authorized by the parent", "verbatim user entries in `## Log`", "verdict per `S#`", "compare the exact output and error text", "isolated state"},
		"opencode/agents/gentle-ai-explore.md": {"until `## Log`"},
	}
	for path, clauses := range want {
		body := []byte(resolvedAgentContract(t, path))
		for _, clause := range clauses {
			if !strings.Contains(string(body), clause) {
				t.Errorf("%s is missing %q", path, clause)
			}
		}
	}
}

// #1731 parity: the Hermes delegation skill and the shared persistence contract
// delegate for a named reason, never for file count, and forward the routing
// block's test-first policy instead of a strict TDD mode.
func TestDelegationSkillsDelegateForReasonAndForwardTestDiscipline(t *testing.T) {
	t.Parallel()

	tests := []struct {
		path     string
		required []string
		retired  []string
	}{
		{
			path: "skills/hermes-ephemeral-delegation/SKILL.md",
			required: []string{
				"a named reason",
				"the applicable test-first policy and runner from `## Implementation Routing`",
				"Write one RED test per requested rule",
				"the **Verify handoff** from the Delegated Verification Gate",
			},
			retired: []string{"4+ files", "multi-file reads", "TDD mode", "strict TDD"},
		},
		{
			path: "skills/_shared/persistence-contract.md",
			required: []string{
				"the applicable test-first policy and runner from `## Implementation Routing`",
				// gentle-ai#6067 (GS-03, GS-10): plain read-back, file as source, never replay, mirror cadence.
				"Read back both writes with the normal read tool; they are not atomic, but never author comparison or reconciliation scripts or gates for them.",
				"After a partial or failed sync, check which writes already applied and continue from that state; never replay an applied write.",
				"The document is the source: a mirror that differs from the document just written is refreshed from it, never a blocker.",
				"Refresh the mirror once per task transition (a task starts, finishes, is blocked, reopened, or dropped) or material plan change, and at close; progress notes and evidence added between those points go to the document only and reach the mirror at the next one.",
				// Sentences the port did not replace stay.
				"If Engram is unavailable, preserve the local document and explicitly mark the mirror pending without blocking independent safe work.",
				"On resume, retrieve the full observation (search results are truncated), read the document and reconcile them before modifying either.",
			},
			retired: []string{"TDD mode", "strict TDD"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()

			body := MustRead(tt.path)
			for _, want := range tt.required {
				if !strings.Contains(body, want) {
					t.Errorf("%s is missing %q", tt.path, want)
				}
			}
			for _, retired := range tt.retired {
				if strings.Contains(body, retired) {
					t.Errorf("%s keeps retired %q", tt.path, retired)
				}
			}
		})
	}
}

// gentle-ai#6067 (gentle-shell#3101 parity): the verifier chooses its evidence
// by change kind, never re-runs the writer's reported suite unless the parent
// passes it as the user's failing command, reproduces a user-reported failure
// with the exact command first and only counts it reproduced when the baseline
// fails with the user's error, leaves adding probes to the writer and an
// authorized commit to the parent, and corrects its own setup once. These rules
// live in the installed shared method; both handoff variants reference it while
// retaining the parent-owned authorization and correction boundaries.
func TestVerifierChecksByChangeKind(t *testing.T) {
	t.Parallel()

	verifier := resolvedAgentContract(t, "opencode/agents/gentle-ai-verify.md")
	shared := MustRead("skills/_shared/odd-orchestrator-sections.md")
	gates := map[string]string{}
	for _, name := range []string{"Delegated Verification Gate (MANDATORY)", "Delegated Verification Gate (MANDATORY) (ODD only)"} {
		start := "<!-- odd-orchestrator-section:" + name + ":start -->"
		end := "<!-- odd-orchestrator-section:" + name + ":end -->"
		_, rest, ok := strings.Cut(shared, start)
		body, _, ok2 := strings.Cut(rest, end)
		if !ok || !ok2 {
			t.Fatalf("shared section %q not found", name)
		}
		gates[name] = body
	}

	rules := []struct {
		name     string
		verifier []string
	}{
		{
			name: "method by change kind",
			verifier: []string{
				"## Evidence by change kind",
				"**External tool or environment** (package managers, CLIs, network services, operating-system behavior): reproduce the real case with the real tool and the configuration the change will meet, plus your own probes.",
				"**Prompt or other contract text**: compare every removed or rewritten sentence with the baseline, one by one, and report each lost qualifier",
				"**Other code**: probes aimed at what the change can break.",
			},
		},
		{
			name: "no re-run of the writer's suite, except the user's failing command",
			verifier: []string{
				"Do not re-run the suite the writer reported: the parent's spot check of one reported command covers the writer's results.",
				"The exception is the command the parent passes as the user's failing command: run it even when it is the writer's reported suite. Run the commands the parent authorizes as your evidence and your own probes.",
			},
		},
		{
			name: "user-reported failure reproduced first",
			verifier: []string{
				"**A fix for a failure the user reported**: first run the user's exact failing command (the parent passes it verbatim, which authorizes it)",
				"against the baseline and against the change, and compare its output with the user's error text.",
				"The failure counts as reproduced only when that command fails on the baseline with the user's error; when it passes there or fails with a different error, report the fix unverified and say which, never verified.",
				"When the handoff does not carry the failing command, report the fix unverified and name the missing command; never guess one.",
				"report that check unverified with its exact command so the parent runs it",
			},
		},
		{
			name:     "writer adds probes, parent commits only when authorized",
			verifier: []string{"for the parent to hand to the writer, who adds them; the parent commits them only when a commit is authorized, otherwise they stay uncommitted in the working tree; you never write them."},
		},
		{
			name:     "one self-correction of the verifier's own setup",
			verifier: []string{"make exactly one corrected attempt and report both attempts; at a second setup failure or a missing prerequisite, stop and report the checks left unrun as unverified, not passed."},
		},
	}
	for _, rule := range rules {
		for _, want := range rule.verifier {
			if !strings.Contains(verifier, want) {
				t.Errorf("%s: gentle-ai-verify.md is missing %q", rule.name, want)
			}
		}
	}

	// The shared handoff retains the authorized-commit sentence and points to the method.
	for name, gate := range gates {
		if !strings.Contains(gate, "The writer adds the probes as regression tests; the parent commits them when authorized.\n") {
			t.Errorf("shared section %q is missing the authorized-commit probe sentence", name)
		}
		if strings.Contains(gate, "The writer commits the probes as regression tests.") {
			t.Errorf("shared section %q keeps the unconditional probe-commit sentence", name)
		}
	}
	if high := "a fresh read-only worker that re-runs the verification commands and inspects the diff without the writer's context."; !strings.Contains(gates["Delegated Verification Gate (MANDATORY) (ODD only)"], high) {
		t.Errorf("ODD-only gate lost the main High bullet text %q", high)
	}

	// Replaced sentences are gone from the verifier, the shared sections, and
	// every hand-maintained orchestrator copy.
	retired := []string{
		"for the parent to hand to the writer to commit",
		"The writer commits the probes",
		"who adds them; the parent commits; you never write them.",
		"The writer adds the probes as regression tests; the parent commits.",
	}
	copies, err := fs.Glob(FS, "*/orchestrator.md")
	if err != nil || len(copies) == 0 {
		t.Fatalf("orchestrator copies: %v (%d)", err, len(copies))
	}
	for _, path := range append([]string{"opencode/agents/gentle-ai-verify.md", "skills/_shared/odd-orchestrator-sections.md"}, copies...) {
		body := MustRead(path)
		for _, phrase := range retired {
			if strings.Contains(body, phrase) {
				t.Errorf("%s still contains replaced sentence %q", path, phrase)
			}
		}
	}

	// Pi and Node scratch details stay out; untouched pinned sentences stay in.
	for _, phrase := range []string{"NODE_COMPILE_CACHE", "NO_UPDATE_NOTIFIER", "env -i", "Setup pitfalls"} {
		if strings.Contains(verifier, phrase) {
			t.Errorf("gentle-ai-verify.md contains Pi/Node scratch detail %q", phrase)
		}
	}
	for _, want := range []string{
		"Read-only means no edits to the repository or its git state",
		"Verify the request, not the writer's work",
		"Do not use review lenses. RDD review remains independent and parent-owned.",
		"Before returning, list every scratch directory you created by exact path in your result so the parent removes it; never delete it yourself.",
		"the parent resolves every unmet item before closing, under the gate's **Correction bounds**.",
	} {
		if !strings.Contains(verifier, want) {
			t.Errorf("gentle-ai-verify.md lost pinned sentence %q", want)
		}
	}
	for name, gate := range gates {
		for _, want := range []string{
			"**Verify handoff**: give the verifier the whole feature document (every `S#`, never one task), the baseline commit, and the probe command forms",
			"`_shared/verify-method.md`",
			"The parent spot check — re-running one reported command before delivery — stays in every tier.",
		} {
			if !strings.Contains(gate, want) {
				t.Errorf("shared section %q lost pinned sentence %q", name, want)
			}
		}
	}
}

// gentle-ai#6067 (GS-07, PD-74 parity): a child resumed in the same child
// session does not re-read what it already read, every generic child returns a
// compact report, the parent passes only the skills the delegated task needs,
// and only the worker's three skill_resolution values are package values.
func TestGenericAgentsResumeWithoutRereadsAndReportCompactly(t *testing.T) {
	t.Parallel()

	resume := "When resumed in the same child session, do not re-read skill files or spec sections you already read there unless they changed, needed details were lost through compaction, or the parent says so; read anything you have not read yet as usual"
	shared := MustRead("skills/_shared/odd-orchestrator-sections.md")
	tests := []struct {
		path     string
		body     string
		required []string
		retired  []string
	}{
		{
			path: "opencode/agents/gentle-ai-worker.md",
			required: []string{
				resume + ". Do not read persistent memory for context. The parent selects and forwards relevant observations.",
				"Return one compact handoff using the schema below; cite exact commands with exit codes and test counts, blockers with `path:line`, and scratch paths, and never restate the task, the spec text, or unchanged file contents.",
				"Report `partial` or `blocked` honestly.",
			},
			retired: []string{"Return one concise handoff using this schema:", "A clean handoff is more valuable than pretending the task is complete."},
		},
		{
			path: "opencode/agents/gentle-ai-explore.md",
			required: []string{
				"read it until `## Log` for the requirements. " + resume + ".",
				"Return a compact handoff of at most ~2k tokens: `path:line` or source-URL/passage evidence, observed relationships, and remaining uncertainty; never restate the task, the spec text, or unchanged file contents. Never claim evidence you did not observe.",
			},
			retired: []string{"Return a compressed handoff with supporting paths, observed evidence and relationships, and remaining uncertainty."},
		},
		{
			path: "opencode/agents/gentle-ai-verify.md",
			required: []string{
				"Passing tests never prove an `S#` whose example was not executed. " + resume + ", including new `## Log` entries.",
				"Return a compact evidence handoff of at most ~2k tokens: the verdict per spec item, exact commands with exit codes, test counts, and observed results, blockers with `path:line`, anything left unverified, and scratch paths; never restate the task or spec beyond the line a finding contradicts, or unchanged file contents. The probe regression tests follow it. Never claim a command ran or a check passed without observed output.",
			},
			retired: []string{"Return a compressed evidence handoff of at most ~2k tokens: exact commands run, observed results, `path:line` evidence, the verdict per spec item, blockers, and anything left unverified; the probe regression tests follow it."},
		},
		{
			path: "skills/_shared/odd-orchestrator-sections.md",
			body: shared,
			required: []string{
				"3. Pass only matching `Path` values to subagents under `## Skills to load before work`, matching the delegated task's own files and actions, never a fixed set: a child that will not commit gets no commit skill, and one that writes no docs gets no docs skill.\n",
				"`gentle-ai-worker` reports only `paths-injected`, `paths-invalid`, or `none`; the fallback values below come from other agents.\n",
				"- `fallback-registry`: the subagent self-loaded skill paths from the registry because parent paths were missing; degraded but auditable.",
			},
			retired: []string{"3. Pass only matching `Path` values to subagents under `## Skills to load before work`.\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()

			body := tt.body
			if body == "" {
				body = resolvedAgentContract(t, tt.path)
			}
			for _, want := range tt.required {
				if !strings.Contains(body, want) {
					t.Errorf("%s is missing %q", tt.path, want)
				}
			}
			for _, retired := range tt.retired {
				if strings.Contains(body, retired) {
					t.Errorf("%s keeps replaced %q", tt.path, retired)
				}
			}
		})
	}
}

// Agent permission envelopes stay local; method assertions follow the explicit reference.
func resolvedAgentContract(t *testing.T, path string) string {
	t.Helper()
	body := MustRead(path)
	if path != "opencode/agents/gentle-ai-verify.md" {
		return body
	}
	for _, clause := range []string{"{{GENTLE_AI_VERIFY_METHOD}}", "Read-only means no edits to the repository or its git state", "Do not delegate to child agents, commit, or push.", "Do not use review lenses. RDD review remains independent and parent-owned."} {
		if !strings.Contains(body, clause) {
			t.Fatalf("verifier envelope missing %q", clause)
		}
	}
	return strings.ReplaceAll(body, "{{GENTLE_AI_VERIFY_METHOD}}", MustRead("skills/_shared/verify-method.md"))
}
