# Configuration

## Bot commands

Send these as plain text messages in any Matrix room or DM with the bot:

| Command | Description |
|---|---|
| `!help` | Show available commands |
| `!restart` | Start a fresh chat session and clear recent room history |
| `!stop` | Abort the active chat turn |
| `!compact` | Compact chat context to reduce token usage |
| `!skills` | List loaded skills |
| `!verify` | Set up cross-signing so the bot's device shows as verified |
| `!background-stop` | Abort the active background task |
| `!background-restart` | Restart the background Pi process |
| `!voice-stop` | Abort the active HTTP voice turn |
| `!voice-restart` | Clear pending voice turns and start a fresh voice session |
| `!voice-compact` | Compact the active voice session |
| `!mcp-stop` | Abort the active MCP request |

## Environment variables

### General

| Variable | Default | Description |
|---|---|---|
| `BARNABY_PI_BINARY` | `pi` | Path to the pi binary |
| `BARNABY_PI_SESSION_DIR` | `/var/lib/barnaby/sessions` | Session data directory |
| `BARNABY_PI_WORKING_DIR` | `/var/lib/barnaby` | Working directory for pi |
| `BARNABY_PI_PROVIDER` | `anthropic` | LLM provider |
| `BARNABY_PI_MODEL` | `claude-opus-4-6` | Model name |
| `BARNABY_PI_IDLE_TIMEOUT` | `30m` | Stop pi after this duration of inactivity |
| `BARNABY_PI_EPHEMERAL` | `false` standalone, `true` in Nix without memory | Keep only the current chat and voice transcripts on disk; enables idle compaction (see [Memory](memory.md)) |
| `BARNABY_PI_COMPACT_ON_IDLE` | `true` in ephemeral mode, otherwise `false` | Compact idle chat and voice sessions before stopping pi |
| `BARNABY_SOUL_FILE` | built-in `SOUL.md` | Path to the system prompt file |
| `BARNABY_PI_SKILLS_DIR` | _(empty)_ | Directory containing skill subdirectories |
| `BARNABY_LOG_LEVEL` | `info` | Log verbosity (`debug`, `info`, `warn`, `error`). `debug` logs full conversation content. |

### Matrix

| Variable | Required | Description |
|---|---|---|
| `BARNABY_MATRIX_HOMESERVER` | Yes | Matrix homeserver URL |
| `BARNABY_MATRIX_USER_ID` | Yes | Bot's Matrix user ID |
| `BARNABY_MATRIX_ACCESS_TOKEN` | Yes | Access token (pass via environment file) |
| `BARNABY_MATRIX_DEVICE_ID` | No | Device ID (auto-resolved if omitted) |
| `BARNABY_MATRIX_PICKLE_KEY` | No | Pickle key for the crypto DB |
| `BARNABY_MATRIX_CRYPTO_DB` | No | Path to the crypto SQLite DB (default `<working-dir>/crypto.db`) |
| `BARNABY_MATRIX_ROOM_ID` | No | Default room for reminders/triggers; also enables multi-room invite handling |
| `BARNABY_ALLOWED_USERS` | No | Comma-separated Matrix user IDs allowed to interact (empty allows all) |

### Background session

Reminders and trigger-pipe events run in a separate Pi process with empty
context on every run. See [Reminders](reminders.md#background-session).

| Variable | Default | Description |
|---|---|---|
| `BARNABY_BACKGROUND_PI_PROVIDER` | `BARNABY_PI_PROVIDER` | Provider override for background runs |
| `BARNABY_BACKGROUND_PI_MODEL` | `BARNABY_PI_MODEL` | Model override for background runs |
| `BARNABY_BACKGROUND_FALLBACK_PI_PROVIDER` | background provider | Provider for the fallback model |
| `BARNABY_BACKGROUND_FALLBACK_PI_MODEL` | _(empty)_ | Fallback model used when a background run hits a provider error |
| `BARNABY_BACKGROUND_FALLBACK_COOLDOWN` | `1h` | How long background runs stay on the fallback model after a failure |
| `BARNABY_BACKGROUND_PI_SESSION_DIR` | `<tmpdir>/barnaby-background` | Working directory for background Pi state (cleared on startup; keep separate per instance) |

### HTTP voice and MCP

Setting `BARNABY_HTTP_LISTEN` enables the Home Assistant voice API in its own Pi
session (`<BARNABY_PI_SESSION_DIR>/voice`). Setting `BARNABY_MCP_BEARER_TOKEN`
also serves `/mcp` on the same listener. See
[Home Assistant voice assistant](voice-assistant.md) and
[MCP endpoint](mcp.md).

| Variable | Default | Description |
|---|---|---|
| `BARNABY_HTTP_LISTEN` | _(empty)_ | TCP listen address (e.g. `0.0.0.0:8787`). Empty disables the HTTP server. |
| `BARNABY_HTTP_BEARER_TOKEN` | _(empty)_ | Bearer token for `/v1/status` and `/v1/turn`. Required when `BARNABY_HTTP_LISTEN` is set. |
| `BARNABY_VOICE_PROMPT_FILE` | _(empty)_ | File appended to the voice worker's system prompt only. Startup fails if unreadable. |
| `BARNABY_VOICE_SHORTCUT_SCRIPT` | _(empty)_ | Executable that can answer a voice turn directly before reaching the voice worker |
| `BARNABY_MCP_BEARER_TOKEN` | _(empty)_ | Bearer token for `/mcp`. Setting it enables MCP (requires `BARNABY_HTTP_LISTEN`). |
| `BARNABY_MCP_SESSION_DIR` | `<tmpdir>/barnaby-mcp` | Directory for MCP Pi sessions (cleared on startup; keep separate per instance) |

## Matrix room behavior

By default, Barnaby runs in **single-room mode**: it joins the first allowed
room it is invited to and ignores later invites.

Setting `BARNABY_MATRIX_ROOM_ID` switches to **multi-room mode**:
- reminders and trigger-pipe messages go to that room by default
- the bot accepts all allowed room invites

All rooms and DMs share one chat session. Unaddressed group messages and
background replies are still recorded in that session, so the agent sees them on
its next turn without calling the model when they arrive.

Only allowed senders contribute room context. If `BARNABY_ALLOWED_USERS` is
unset, everyone is allowed — set it when other room members shouldn't influence
the agent's context or send it attachments.

## File handling

**Receiving files** — When someone sends an image, audio clip, video, or
document (up to 50 MiB), Barnaby sees the filename and caption and downloads the
file on demand via `download_attachment`. Downloads are temporary and can be
fetched again as long as the media is still on Matrix.

**Sending files** — Pi can send files by including
`<sendfile>/absolute/path</sendfile>` in its reply. Barnaby strips the tags and
uploads each file to Matrix.

## Extension scripts

Barnaby checks at startup that any configured script path is executable.

### Group message routing

By default, every group message goes to the agent. Set
`BARNABY_GROUP_TRIGGER_SCRIPT` to an executable that decides which ones should.
DMs and `!commands` bypass it.

The script receives the room's last 20 messages (oldest first) and the current
message as JSON on stdin:

```json
{
  "history": [
    {"from": "Gwen", "is_bot": false, "ago": "3m", "text": "barnaby, when do the bins go out?"},
    {"from": "Barnaby", "is_bot": true, "ago": "2m", "text": "Tuesday morning, before 7am."}
  ],
  "message": {"from": "Gwen", "text": "and recycling?"}
}
```

Exit `0` to send the message to the agent, or `1` to skip it (skipped messages
are still recorded in the chat session). Any other exit code, or running longer
than 10 seconds, logs a warning and sends the message anyway — a broken script
makes the bot chatty, not deaf. The script runs inline, so a slow one delays
every room. Whatever the script prints to stdout is logged alongside its input.

See [`examples/group_trigger.py`](../examples/group_trigger.py) for an example
using OpenRouter (`OPENROUTER_API_KEY`, `BARNABY_AGENT_NAME`).

### Voice shortcuts

Set `BARNABY_VOICE_SHORTCUT_SCRIPT` to an executable that intercepts simple
voice turns before they reach the voice worker. It receives the `/v1/turn`
request body on stdin:

```json
{
  "request_id": "35cc6ab3-12fe-4bc5-8dda-31f599d5ce78",
  "text": "5 minute timer",
  "context": {"area_id": "kitchen", "device_id": "voice_pe_kitchen", "language": "en-US"}
}
```

Exit `0` to handle the turn immediately using trimmed stdout as the spoken
reply. Exit `1` to pass the turn to the voice worker. Any other exit code, or
running longer than 10 seconds, logs a warning and falls back to the voice
worker. Write diagnostics to stderr so they don't end up in the spoken reply.

### Progress updates

Set `BARNABY_PROGRESS_SCRIPT` to an executable that summarizes long-running chat
turns into a live status message in Matrix. The script receives the request, the
previous status, and any new Pi messages as JSON on stdin:

```json
{
  "request": "---\nfrom: Gwen @gwen:kulak.us\n---\nwhat's on the calendar this week?",
  "summary": "Checking the family calendar",
  "messages": [
    {"role": "assistant", "content": [{"type": "toolCall", "name": "bash", "arguments": {"command": "calendar_cli list --week"}}]},
    {"role": "toolResult", "toolName": "bash", "content": [{"type": "text", "text": "Mon: bins…"}]}
  ]
}
```

Print the new status line on stdout; empty or unchanged output leaves the status
message alone. A nonzero exit or 10-second timeout logs a warning and skips the
update. See [`examples/progress.py`](../examples/progress.py) for an example.

## Secrets and authentication

**API key** — Put `ANTHROPIC_API_KEY` (or your provider's equivalent) and Matrix
secrets in an environment file and pass it through `environmentFiles`. API keys
don't expire and are the simplest option.

```nix
services.barnaby.instances.barnaby.environmentFiles = [
  /run/secrets/barnaby-env
];
```

**OAuth (Claude Pro/Max)** — To use an Anthropic subscription instead of an API
key, run the host wrapper installed by the NixOS module:

```bash
sudo barnaby-pi auth login
```

Open the printed URL in any browser, log in, and paste the redirect URL back
into the terminal. The refresh token persists across restarts.
