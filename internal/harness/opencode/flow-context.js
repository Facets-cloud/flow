import { spawn } from "node:child_process"

const FLOW = process.env.FLOW_BIN ?? "flow"

const run = (command, args, input) =>
  new Promise((resolve) => {
    const child = spawn(command, args, { stdio: ["pipe", "pipe", "ignore"] })
    let stdout = ""
    const timer = setTimeout(() => child.kill(), 15000)
    child.stdout.on("data", (chunk) => {
      stdout += chunk.toString()
    })
    child.on("error", () => {
      clearTimeout(timer)
      resolve("")
    })
    child.on("close", () => {
      clearTimeout(timer)
      resolve(stdout)
    })
    if (input !== undefined) child.stdin.write(input)
    child.stdin.end()
  })

const runFlowHook = async (subcommand, stdinJson) => {
  const text = (await run(FLOW, ["hook", subcommand], stdinJson)).trim()
  if (!text) return ""
  try {
    const parsed = JSON.parse(text)
    return parsed.hookSpecificOutput?.additionalContext ?? ""
  } catch {
    return ""
  }
}

export default {
  id: "flow-context",
  async setup(ctx) {
    const pendingSessionContext = new Map()
    const pendingTurnContext = new Map()
    const sessionStartSeen = new Set()

    await ctx.session.hook("context", async (event) => {
      try {
        const sessionID = event.sessionID
        if (!sessionStartSeen.has(sessionID)) {
          sessionStartSeen.add(sessionID)
          const context = await runFlowHook("session-start", JSON.stringify({ session_id: sessionID }))
          if (context) pendingSessionContext.set(sessionID, context)
        }
        const promptText = event.messages
          .filter((message) => message.role === "user")
          .map((message) => message.content?.filter((part) => part.type === "text").map((part) => part.text).join("\n"))
          .join("\n")
        const turnContext = await runFlowHook(
          "user-prompt-submit",
          JSON.stringify({ session_id: sessionID, prompt: promptText }),
        )
        if (turnContext) pendingTurnContext.set(sessionID, turnContext)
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
