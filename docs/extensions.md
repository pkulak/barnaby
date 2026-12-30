# Extensions

Pi supports
[extensions](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/extensions.md)
— TypeScript modules that hook into the agent lifecycle and register custom
tools.

## NixOS module

Set a bundled extension to `true`, `false` to disable it, or pass a path to a
custom `.ts` file or directory with an `index.ts`:

```nix
services.barnaby.instances.barnaby.extensions = {
  reminders = true;                  # bundled extension
  my-ext = ./extensions/my-ext.ts;   # custom extension
};
```

To pass extra keys to pi's `settings.json` (such as `packages` or `compaction`),
use `piSettings`:

```nix
services.barnaby.instances.barnaby.piSettings = {
  compaction.enabled = true;
};
```

## Bundled extensions

- **`reminders`** — Structured tools for scheduling, listing, and canceling
  one-shot and recurring reminders. See [Reminders](reminders.md).

## Writing an extension

Export a default function receiving `ExtensionAPI` (see the
[pi extensions docs](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/extensions.md)
for the full API):

```typescript
import type { ExtensionAPI } from "@mariozechner/pi-coding-agent";

export default function (pi: ExtensionAPI) {
  pi.on("agent_end", async (event) => {
    // react to agent lifecycle events
  });

  pi.registerTool({
    name: "my_tool",
    // register custom tools callable by the LLM
  });
}
```
