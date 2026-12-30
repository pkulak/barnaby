# Barnaby

Barnaby is a Matrix bot that puts an AI agent in your group chats. It's built for
rooms where most messages aren't meant for the bot: it reads along, keeps
skipped messages in its context, and replies when someone addresses it.

The agent is [pi](https://github.com/earendil-works/pi), a coding agent with
built-in tools, session persistence, compaction, and multi-provider LLM support.
Barnaby runs pi as a subprocess and handles Matrix, scheduling, and optional
HTTP interfaces.

## What it does

- Joins one or more Matrix rooms and includes the time, sender, and room with
  each message.
- Optionally runs a script to decide which group messages need a reply (see
  [Group message routing](docs/configuration.md#group-message-routing)). Skipped
  messages stay in the chat session without calling the model, so the agent has
  them next time it's addressed.
- Can react instead of replying, or return `NO_REPLY` to stay quiet.
- Runs one-shot reminders, recurring cron reminders, and external trigger pipes
  in a separate background session.
- Optionally exposes an HTTP voice API for Home Assistant Assist and an MCP
  endpoint for other AI assistants, each in its own session.

Matrix is the only chat transport.

> [!WARNING]
> There is no whitelisting, permission system, or tool filtering. Trying to bolt
> that onto LLM tool use is futile — the model will find a way around it. The
> only real protection is isolation. **Run Barnaby in a NixOS container, VM, or
> similar sandbox.** The included NixOS module runs each instance in its own
> systemd-nspawn container. Don't run it on a machine where you'd mind the LLM
> running arbitrary commands.

## Documentation

- **[Tutorial](docs/tutorial.md)** — NixOS deployment with Matrix
- **[Configuration](docs/configuration.md)** — Commands, environment variables, scripts, and authentication
- **[Home Assistant voice assistant](docs/voice-assistant.md)** — HTTP text-turn API and Assist setup
- **[MCP endpoint](docs/mcp.md)** — Exposing Barnaby to another AI assistant, such as LibreChat
- **[Skills](docs/skills.md)** — Bundled and custom markdown skills
- **[Extensions](docs/extensions.md)** — TypeScript lifecycle hooks and custom tools
- **[Reminders](docs/reminders.md)** — One-shot reminders, cron schedules, and trigger pipes
- **[Memory](docs/memory.md)** — Nightly notes from past sessions and ephemeral mode

## Origins

Barnaby started in April 2026 as a fork of
[pinpox/opencrow](https://github.com/pinpox/opencrow), which is built around
one-on-one chat. It's developed independently now and doesn't track upstream.
