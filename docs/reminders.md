# Reminders

Barnaby supports one-shot and recurring reminders, checked on a one-minute
schedule and executed in a separate background session.

Enable the bundled `reminders` extension to give the agent reminder tools:

```nix
services.barnaby.instances.barnaby.extensions.reminders = true;
```

Outside Nix, make sure `sqlite3` is on `PATH`.

The extension provides five tools:

- `remind_at(when, prompt)` — schedule a one-shot reminder
- `remind_cron(cron, timezone, prompt, end_at?, state?)` — schedule a recurring reminder
- `remind_update_state(id, state)` — replace a recurring reminder's state
- `remind_list()` — list pending one-shot and recurring reminders, including state
- `remind_cancel(id, recurring)` — cancel a one-shot reminder or recurring series

Reminder prompts must be self-contained because the background session has no
chat history. Reminders reply in the room where they were scheduled (or the
default room if set from voice or a background run), unless the prompt already
contains `<send-to>`.

## Schedules and limits

One-shot timestamps and optional recurring `end_at` values use ISO 8601 with an
explicit timezone. Recurring reminders take a five-field cron expression
(`minute hour day-of-month month day-of-week`) and an IANA timezone:

```text
cron:     0 12 * * 1
timezone: America/Los_Angeles
```

Only series that run at most once a day (a single number in both minute and hour
fields) may omit `end_at`. More frequent schedules (such as `*/3 * * * *`) must
set `end_at` within 7 days so agents don't leave fast polling jobs running
indefinitely.

Recurring reminders are best-effort: missed or failed runs aren't retried, and
downtime doesn't trigger catch-up runs. A recurring occurrence is skipped if 5
background triggers are already queued (one-shot reminders and trigger-pipe
events aren't capped). Reaching `end_at` or canceling deletes the series, though
an already-queued occurrence may still run.

## Remembering values between runs

Pass a JSON object as `state` to `remind_cron` when a run needs to compare
against the previous run (for example, `{"home":10,"away":7}` for a score
monitor). Each trigger includes the series ID and current state:

```text
Series ID: 29
State: {"home":10,"away":7}
```

Call `remind_update_state(id, state)` to replace the whole object. State
persists across restarts and is deleted when the series ends or is canceled.

## Background session

Reminders and trigger-pipe events run in a dedicated background Pi process with
empty context on every run, sharing the normal working directory, tools, skills,
and soul. Tool calls and infrastructure errors are logged instead of posted to
Matrix; normal replies go to Matrix, and `NO_REPLY` stays silent.

You can use a cheaper model for background work, with an optional fallback when
that provider fails:

- `BARNABY_BACKGROUND_PI_PROVIDER` / `BARNABY_BACKGROUND_PI_MODEL` — override
  the chat provider and model
- `BARNABY_BACKGROUND_FALLBACK_PI_MODEL` /
  `BARNABY_BACKGROUND_FALLBACK_PI_PROVIDER` — finish a failed run on another
  model (must be in pi's model registry) and stay on it for
  `BARNABY_BACKGROUND_FALLBACK_COOLDOWN` (default `1h`)

Use `!background-stop` in Matrix to abort the active background task, or
`!background-restart` to restart the background process. Both leave chat and
queued reminders alone.

## Trigger pipe

External processes can trigger the background agent by writing a line to:

```text
<session-dir>/trigger.pipe
```

Each line is queued as a separate trigger. The FIFO is unauthenticated and mode
`0664` — any process that can write to it can run arbitrary prompts with full
tool access, so keep only trusted processes in the `barnaby` group.
