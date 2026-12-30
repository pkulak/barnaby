# Memory

Barnaby can turn quiet conversations into nightly markdown notes and give the
agent an index to search them.

Nix instances default to **ephemeral sessions**. Enable memory to keep past
sessions and generate notes:

```nix
services.barnaby.instances.barnaby.memory.enable = true;
```

## Ephemeral sessions

With memory off, Barnaby keeps only the current chat and voice transcripts on
disk. Both resume across idle shutdowns and service restarts, and idle sessions
are compacted and eventually rotated to a fresh session (carrying over recent
room messages on the next chat turn).

Use `!restart` or `!voice-restart` to delete the active transcript immediately.

> [!WARNING]
> Turning memory off deletes all but the most recently modified chat and voice
> transcripts on the next startup. Existing notes and compressed archives stay
> in place.

Outside Nix, set `BARNABY_PI_EPHEMERAL=true` to enable ephemeral sessions.

## How memory works

A `barnaby-memory` timer runs at 03:00 inside the container. It finds up to 10
sessions in `BARNABY_PI_SESSION_DIR` that haven't changed in 3 days (never
touching the newest session) and writes a markdown note for each non-trivial
one:

- Notes are saved to `~/memory/YYYY/MM/<date>-<title>.md`, with an index at
  `~/memory/INDEX.md`.
- Raw transcripts are compressed into `~/session-archive/<instance>/` and linked
  from each note so the agent can search them with `zstdcat` when an exact quote
  is needed.
- The agent's system prompt gets instructions for searching notes and archives,
  and chat runs include `INDEX.md`.

The summarization prompt is in [`memory/chat.md`](../memory/chat.md).

## Options

| Option | Default | Description |
|---|---|---|
| `memory.enable` | `false` | Enables the nightly timer and memory prompt/index |
| `memory.directory` | `/var/lib/<instance>/memory` | Host directory for notes (always mounted at `~/memory` in the container) |
| `memory.model` | Chat model | Model for writing notes, as `provider/id` with an optional `:thinking` suffix |

Each note runs `memory.model` over the full session, so a cheaper model lowers
cost at the expense of note quality. A `memory.directory` outside the state
directory is bind-mounted read-write and must already exist and be writable by
the container's `barnaby` user.

## Running it by hand

From the host:

```bash
sudo systemctl -M barnaby start barnaby-memory
sudo journalctl -M barnaby -u barnaby-memory
```

The service logs a JSON summary of notes written, failures, and remaining idle
sessions. A session that fails twice is skipped until its entry is removed from
`/var/lib/<instance>/session-compact/failures.json`.

## Using the script outside Barnaby

[`memory/session-compact.py`](../memory/session-compact.py) also works on
standalone pi sessions. Pass each store as `--source NAME:KIND:SESSIONS:NOTES`
(`chat` for one agent's sessions, `coding` for per-project directories like
`~/.pi/agent/sessions`). Only a `chat` prompt ships with Barnaby, so pass
`--prompt coding=FILE` for coding sessions:

```bash
memory/session-compact.py \
  --source laptop:coding:~/.pi/agent/sessions:~/notes/sessions/laptop \
  --prompt coding=~/notes/coding-prompt.md \
  --model openrouter/deepseek/deepseek-flash-latest:medium \
  run --limit 5
```

Useful flags:

- `plan --dry-run --limit 100` — preview what's waiting without modifying anything
- `--no-index` — skip rebuilding `INDEX.md`
- `--no-notes` — archive all idle sessions without writing notes (needs no model
  or prompt; ignores `--limit`)
