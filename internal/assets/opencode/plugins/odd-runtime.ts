// gentle-ai:managed odd-runtime/v1
import type { Plugin } from "@opencode-ai/plugin"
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

const oddRuntime: Plugin = async ({ client, directory: cwd }) => {
  const abort = new AbortController()
  const run = bridge(cwd, abort.signal)
  const running = new Map<string, string>()
  const key = (session: string, call: string) => JSON.stringify([session, call])
  async function root(id: string) {
    if (!id || abort.signal.aborted) return false
    try {
      const { data } = await client.session.get({ path: { id }, signal: abort.signal })
      return data?.id === id && data.parentID === undefined
    } catch { return false }
  }

  return {
    dispose: async () => { abort.abort(); running.clear() },
    // V1 may expose the assistant message only on the running tool part.
    event: async ({ event }) => {
      if (abort.signal.aborted || event.type !== "message.part.updated") return
      const part = event.properties.part
      if (part.type !== "tool") return
      const id = key(part.sessionID, part.callID)
      if (part.state.status === "running") running.set(id, part.messageID)
      else running.delete(id)
    },
    "tool.execute.before": async ({ sessionID, tool }, output) => {
      if (tool !== "task") return
      const task = delegation(output.args?.subagent_type, output.args?.prompt)
      if (!task || !await root(sessionID)) return
      const reason = await run({ event: "before", cwd, tool, ...task })
      if (reason) throw new Error(reason)
    },
    "tool.execute.after": async (input, output) => {
      const { sessionID, callID, tool, args } = input
      const id = key(sessionID, callID)
      const messageID = "messageID" in input && typeof input.messageID === "string" ? input.messageID : running.get(id)
      running.delete(id)
      if (!messageID || !callID || typeof output.output !== "string" || "error" in output ||
          (tool === "task" && !delegation(args?.subagent_type, args?.prompt)) || !await root(sessionID)) return
      try {
        const { data } = await client.session.message({ path: { id: sessionID, messageID }, signal: abort.signal })
        const info = data?.info
        if (info?.role !== "assistant" || info.id !== messageID || info.sessionID !== sessionID ||
            info.error || !info.parentID || info.parentID === messageID) return
        const todos = tool === "todowrite" && Array.isArray(args?.todos)
          ? args.todos.map((item: unknown) => ({ status: item && typeof item === "object" &&
              "status" in item && typeof item.status === "string" ? item.status : undefined }))
          : undefined
        const notice = await run({ event: "after", sessionID, requestID: info.parentID, callID, tool,
          bytes: Buffer.byteLength(output.output), todos })
        if (notice) output.output += "\n\n[Gentle AI ODD]\n" + notice
      } catch { /* Missing parent: do not guess a user request. */ }
    },
  }
}

export default oddRuntime
