import { spawn } from "node:child_process"

const FLOW = process.env.FLOW_BIN ?? "flow"

const run = (command, args, input) =>
  new Promise((resolve) => {
    const child = spawn(command, args, { stdio: ["pipe", "pipe", "ignore"] })
    let stdout = ""
    const timer = setTimeout(() => {
      child.kill("SIGKILL")
      child.stdout.destroy()
      resolve({ ok: false, text: "" })
    }, 15000)
    child.stdout.on("data", (chunk) => {
      stdout += chunk.toString()
    })
    child.on("error", () => {
      clearTimeout(timer)
      resolve({ ok: false, text: "" })
    })
    child.on("close", (code) => {
      clearTimeout(timer)
      resolve({ ok: code === 0, text: stdout })
    })
    child.stdin.on("error", () => {})
    if (input !== undefined) child.stdin.write(input)
    child.stdin.end()
  })

const runFlowHook = async (subcommand, stdinJson) => {
  const result = await run(FLOW, ["hook", subcommand], stdinJson)
  if (!result.ok) return { ok: false, context: "" }
  const text = result.text.trim()
  if (!text) return { ok: true, context: "" }
  try {
    const parsed = JSON.parse(text)
    return { ok: true, context: parsed.hookSpecificOutput?.additionalContext ?? "" }
  } catch {
    return { ok: false, context: "" }
  }
}

export default {
  id: "flow-context",
  async setup(ctx) {
    const pendingSessionContext = new Map()
    const pendingTurnContext = new Map()
    const sessionStartSeen = new Set()
    const sessionStartPending = new Set()

    await ctx.session.hook("context", async (event) => {
      try {
        const sessionID = event.sessionID
        if (!sessionStartSeen.has(sessionID) && !sessionStartPending.has(sessionID)) {
          sessionStartPending.add(sessionID)
          try {
            const result = await runFlowHook("session-start", JSON.stringify({ session_id: sessionID }))
            if (result.ok) {
              sessionStartSeen.add(sessionID)
              if (result.context) pendingSessionContext.set(sessionID, result.context)
            }
          } finally {
            sessionStartPending.delete(sessionID)
          }
        }
        const promptText = event.messages
          .filter((message) => message.role === "user")
          .map((message) => message.content?.filter((part) => part.type === "text").map((part) => part.text).join("\n"))
          .join("\n")
        const turnResult = await runFlowHook(
          "user-prompt-submit",
          JSON.stringify({ session_id: sessionID, prompt: promptText }),
        )
        if (turnResult.ok && turnResult.context) pendingTurnContext.set(sessionID, turnResult.context)
        const injections = []
        const sessionContext = pendingSessionContext.get(sessionID)
        if (sessionContext) {
          pendingSessionContext.delete(sessionID)
          injections.push(sessionContext)
        }
        const turnInjection = pendingTurnContext.get(sessionID)
        if (turnInjection) {
          pendingTurnContext.delete(sessionID)
          injections.push(turnInjection)
        }
        if (injections.length === 0 || !Array.isArray(event.messages)) return
        const text = `<flow-context>\n${injections.join("\n\n")}\n</flow-context>`
        const alreadyPresent = event.messages.some((message) =>
          message.content?.some((part) => part.type === "text" && part.text?.includes("<flow-context>")),
        )
        if (!alreadyPresent) {
          event.messages.unshift({ role: "user", content: [{ type: "text", text }] })
        }
      } catch {}
    })
  },
}
