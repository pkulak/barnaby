/**
 * Room Context Extension — built into barnaby
 *
 * Barnaby sends `/room-context <text>` for each room message that doesn't
 * start a turn: unaddressed group chat and the background worker's posts.
 * The command records the text in the session as a custom message without
 * calling the model, so the agent sees it on its next turn and the session
 * file keeps it. Barnaby embeds this file and loads it with --extension.
 */

import { request } from "node:http";
import { join } from "node:path";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";

function download(id: string, signal?: AbortSignal) {
  return new Promise<string>((resolve, reject) => {
    const req = request({
      socketPath: join(process.env.BARNABY_SESSION_DIR!, "attachments.sock"),
      method: "POST",
      path: "/download?" + new URLSearchParams({ id }),
      signal,
    }, (res) => {
      let body = "";
      res.setEncoding("utf8");
      res.on("data", (chunk) => { body += chunk; });
      res.on("error", reject);
      res.on("end", () => {
        if (res.statusCode === 200) resolve(body);
        else reject(new Error(body.trim()));
      });
    });
    req.on("error", reject);
    req.end();
  });
}

export default function roomContext(pi: ExtensionAPI) {
  pi.registerTool({
    name: "download_attachment",
    label: "Download Matrix attachment",
    description: "Download a Matrix attachment to a temporary path. Use the six-character ID from its attachment marker.",
    parameters: Type.Object({ id: Type.String() }),
    async execute(_id, { id }, signal) {
      const path = await download(id, signal);
      return { content: [{ type: "text", text: path }], details: {} };
    },
  });

  pi.registerCommand("room-context", {
    description: "Record a room message without starting a turn",
    handler: async (text) => {
      pi.sendMessage(
        { customType: "room-context", content: text, display: true },
        { triggerTurn: false },
      );
    },
  });
}
