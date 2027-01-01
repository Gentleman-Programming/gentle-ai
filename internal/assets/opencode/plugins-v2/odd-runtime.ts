// gentle-ai:managed odd-runtime/v2
import { Plugin } from "@opencode/plugin"
import { execFile } from "node:child_process"

// Each version ships alone. Keep policy and progress in gentle-ai, not the plugin.
function delegation(agent: unknown, prompt: unknown) {
  if (typeof prompt !== "string" || typeof agent !== "string") return
  // Do not export arbitrary task prompts, including reviewer and command payloads.
  if (agent === "gentle-ai-worker" ? !prompt.startsWith("ODD role:") :
      !["gentle-ai-verify", "odd-worker", "odd-verify"].includes(agent)) return
  return { agent, prompt }
}

function bridge(cwd: string, signal: AbortSignal) {
  return async (event: Record<string, unknown>): Promise<string | undefined> => {
    try {
      const body = JSON.stringify(event)
      if (signal.aborted || Buffer.byteLength(body) > 1024 * 1024) return
      const { PATH, HOME, USERPROFILE, SystemRoot } = process.env
      const raw = await new Promise<string>((resolve, reject) => {
        const child = execFile("gentle-ai", ["odd", "hook", "--agent", "opencode"],
          { cwd, env: { PATH, HOME, USERPROFILE, SystemRoot }, signal, timeout: 4000,
            killSignal: "SIGKILL", maxBuffer: 16384, windowsHide: true },
          (error, stdout) => error ? reject(error) : resolve(stdout))
        child.stdin?.on("error", reject)
        child.stdin?.end(body)
      })
      const reply = JSON.parse(raw)
      if (signal.aborted || !reply || typeof reply !== "object" || Array.isArray(reply)) return
      const before = event.event === "before"
      if (Object.keys(reply).length !== (before ? 2 : 1) || (before && reply.decision !== "deny")) return
      const text = before ? reply.reason : reply.additionalContext
      if (typeof text === "string" && text.trim()) return text
    } catch { /* No decision on bridge or protocol failure. */ }
  }
}

export default Plugin.define({
  id: "gentle-ai.odd-runtime",
  async setup(ctx) {
    const cwd = ctx.location.directory
    const abort = new AbortController()
    const { signal } = abort
    const run = bridge(cwd, signal)
    const registrations: Array<{ dispose(): Promise<void> }> = []
    const cleanup = async () => {
      abort.abort()
      await Promise.all(registrations.map(hook => hook.dispose()))
    }
    async function root(sessionID: string) {
      if (!sessionID || signal.aborted) return false
      try {
        const session = await ctx.session.get({ sessionID }, { signal })
        return session?.id === sessionID && session.parentID === undefined
      } catch { return false }
    }
    function taskInput(input: unknown) {
      if (input && typeof input === "object" && "agent" in input && "prompt" in input)
        return delegation(input.agent, input.prompt)
    }
    try {
      registrations.push(await ctx.tool.hook("execute.before", async call => {
        if (call.tool !== "subagent") return
        const task = taskInput(call.input)
        if (!task || !await root(call.sessionID)) return
        const reason = await run({ event: "before", cwd, tool: call.tool, ...task })
        if (reason) throw new Error(reason)
      }))
      registrations.push(await ctx.tool.hook("execute.after", async call => {
        const { sessionID, messageID, id: callID, tool } = call
        if (call.status !== "completed" || !messageID || !callID || typeof call.result.content !== "string" ||
            (tool === "subagent" && !taskInput(call.input)) || !await root(sessionID)) return
        try {
          // Correlate this assistant, never the latest user in a concurrent session.
          const messages = await ctx.session.context({ sessionID }, { signal })
          let requestID: string | undefined
          for (const message of messages) {
            if (message.type === "user") requestID = message.id
            if (message.id !== messageID) continue
            if (message.type !== "assistant" || message.error || !requestID || requestID === messageID) return
            const notice = await run({ event: "after", sessionID, requestID, callID, tool,
              bytes: Buffer.byteLength(call.result.content) })
            if (notice) call.result = { ...call.result, content: call.result.content + "\n\n[Gentle AI ODD]\n" + notice }
            return
          }
        } catch { /* Context unavailable: leave the completed result alone. */ }
      }))
    } catch (error) { await cleanup(); throw error }
    return cleanup
  },
})
