import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";

// Barnaby's soul supplies the identity, the tool declarations describe the
// tools, and Pi's developer documentation isn't for people chatting with us.
const STRIPPED_SECTIONS = ["preamble", "tools", "docs"] as const;

interface SystemMessageLike {
  role: string;
  sections?: Record<string, string | null>;
}

function fatal(ctx: ExtensionContext, reason: string): never {
  const message = `strip-pi-prompt: ${reason} Update this extension for the new Pi prompt format.`;

  ctx.abort();
  // Pi logs extension errors but keeps the RPC process alive. Exit so
  // Barnaby reports the failure instead of sending the unmodified prompt.
  setImmediate(() => process.exit(1));
  throw new Error(message);
}

export default function stripPiPrompt(pi: ExtensionAPI) {
  let customPrompt = false;

  pi.on("before_agent_start", (event) => {
    customPrompt = Boolean(event.systemPromptOptions.customPrompt);
  });

  pi.on("context_with_system", (event, ctx) => {
    if (customPrompt) return;

    const head = event.messages.find((m) => (m as SystemMessageLike).role === "system") as
      | SystemMessageLike
      | undefined;
    if (!head || !head.sections) {
      fatal(ctx, "The leading system message has no structured sections.");
    }

    const missing = STRIPPED_SECTIONS.filter((name) => head.sections?.[name] === undefined);
    if (missing.length > 0) {
      fatal(ctx, `Missing expected system prompt section(s): ${missing.join(", ")}.`);
    }

    const messages = event.messages.map((message) => {
      const system = message as SystemMessageLike;
      if (system.role !== "system" || !system.sections) return message;

      const sections = { ...system.sections };
      for (const name of STRIPPED_SECTIONS) {
        delete sections[name];
      }
      return { ...message, sections };
    });

    return { messages };
  });
}
