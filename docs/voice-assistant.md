# Home Assistant voice assistant

Barnaby can act as the conversation agent in a Home Assistant Assist pipeline.
Home Assistant handles the wake word, audio capture, speech-to-text, and
text-to-speech; Barnaby receives the transcribed text over HTTP, runs it in a
dedicated Pi session, and returns text to speak.

The voice worker shares the normal provider, model, soul, working directory,
skills, and tools, with separate conversation context. To add voice-only
instructions (such as TTS markup), put them in a file and set
`BARNABY_VOICE_PROMPT_FILE`.

This is an addition to the Matrix bot, not a standalone mode. Matrix
configuration is still required, and Matrix is used to manage the voice session
and receive files or messages sent from spoken requests.

## Enable the HTTP endpoint

Set `BARNABY_HTTP_LISTEN` and put a random `BARNABY_HTTP_BEARER_TOKEN` in an
environment file:

```nix
services.barnaby.instances.barnaby = {
  environment.BARNABY_HTTP_LISTEN = "0.0.0.0:8787";
  environmentFiles = [
    /run/secrets/barnaby-env
  ];
};

# If Home Assistant connects through the host firewall
networking.firewall.allowedTCPPorts = [ 8787 ];
```

```text
# /run/secrets/barnaby-env
BARNABY_HTTP_BEARER_TOKEN=replace-with-a-random-secret
```

Barnaby refuses to start if `BARNABY_HTTP_LISTEN` is set without
`BARNABY_HTTP_BEARER_TOKEN`.

Verify the endpoint before configuring Home Assistant:

```bash
curl \
  -H "Authorization: Bearer $BARNABY_TOKEN" \
  http://barnaby.example.test:8787/v1/status
```

```json
{
  "status": "ok",
  "ready": true,
  "active": false,
  "queue_depth": 0,
  "session_active": false
}
```

`session_active` is `false` before the first turn and after the idle timeout;
the process starts on demand. An unauthenticated `GET /healthz` endpoint also
returns `{"status":"ok"}` for basic reachability checks.

## Install the Home Assistant integration

The custom integration isn't packaged for HACS. Copy
`integrations/home_assistant/custom_components/barnaby` into Home Assistant's
`/config/custom_components/` directory, then restart Home Assistant:

```bash
mkdir -p /config/custom_components
cp -a integrations/home_assistant/custom_components/barnaby \
  /config/custom_components/
```

Go to **Settings → Devices & services → Add integration**, select **Barnaby**,
and enter the base URL (e.g. `http://barnaby.example.test:8787`) and bearer
token. Setup calls `GET /v1/status` to verify both before saving.

The integration is tested against Home Assistant 2026.5 and uses the current
conversation entity API; older releases may not load it.

## Configure the Assist pipeline

In your Assist pipeline, select **Barnaby** as the conversation agent. Leave
**Prefer handling commands locally** enabled so Home Assistant handles built-in
intents directly and sends conversational or tool-heavy requests to Barnaby.

The integration forwards the conversation ID, device/satellite ID, area ID,
language, and user ID when available, so requests like "turn on the lights in
here" know which area they came from.

## HTTP API

`POST /v1/turn` runs one synchronous text turn. Callers supply a UUID in
`request_id` for deduplication and cancellation:

```bash
curl \
  -H "Authorization: Bearer $BARNABY_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "request_id": "35cc6ab3-12fe-4bc5-8dda-31f599d5ce78",
    "text": "Turn on the lights in here",
    "context": {
      "conversation_id": "01JEXAMPLE",
      "device_id": "voice_satellite_kitchen",
      "area_id": "kitchen",
      "language": "en",
      "user_id": "alice"
    }
  }' \
  http://barnaby.example.test:8787/v1/turn
```

Response:

```json
{
  "request_id": "35cc6ab3-12fe-4bc5-8dda-31f599d5ce78",
  "text": "I turned on the kitchen lights.",
  "delivery": "voice"
}
```

### Request and response fields

| Request field | Required | Description |
|---|---:|---|
| `request_id` | Yes | UUID for retry deduplication and cancellation |
| `text` | Yes | Transcribed user request (trimmed; max 16 KiB UTF-8) |
| `context` | No | Optional metadata (`conversation_id`, `device_id`, `area_id`, `language`, `user_id`; max 1 KiB UTF-8 each) |

Unknown JSON fields are rejected. The total body limit is 64 KiB.

`delivery` in the response is `voice` for a spoken reply, or `matrix` when the
content was routed to Matrix instead.

### Errors

Errors return `{"error": {"code": "...", "message": "..."}}`:

| Status | Meaning |
|---:|---|
| `400` | Invalid JSON, UUID, text, or context |
| `401` | Missing or incorrect bearer token |
| `409` | `request_id` was already used with different content |
| `413` | Request body or `text` exceeds its size limit |
| `429` | Queue full (1 active, 4 queued); includes `Retry-After: 5` |
| `502` | Pi or the model provider failed the turn |
| `503` | Voice session is stopping or restarting |
| `504` | Turn exceeded its 90-second deadline |

### Queue and retries

Voice turns run one at a time, with up to 4 queued behind the active turn. The
90-second deadline starts when the request is accepted, so queue wait counts
against it.

Completed results are cached for 5 minutes: retrying the same `request_id` with
identical text and context returns (or waits for) the original result, while
reusing it with different content returns `409`. Disconnecting cancels the
queued or active turn, and restarts discard pending voice turns so spoken
commands are never replayed.

## Matrix delivery from voice

Normal replies go only to Home Assistant. The voice agent can still use
Barnaby's response tags:

- `<send-to>ROOM_ID</send-to>` sends the reply and any files to that Matrix
  room; Home Assistant receives a short spoken acknowledgement (`delivery: "matrix"`).
- `<sendfile>/absolute/path</sendfile>` without `<send-to>` uploads the file to
  `BARNABY_MATRIX_ROOM_ID` while the text is spoken. Without a default room, the
  spoken reply notes that the file couldn't be sent.

## Managing the voice session

Voice text is always sent to the agent. Admin commands go through Matrix:

| Command | Description |
|---|---|
| `!voice-stop` | Abort the active voice turn; queued turns stay queued |
| `!voice-restart` | Abort pending turns, clear the queue, and start a fresh voice session |
| `!voice-compact` | Compact the active voice session and post the summary to Matrix |

Service restarts resume the voice session; use `!voice-restart` to clear it.

## Security and privacy

Treat `BARNABY_HTTP_BEARER_TOKEN` as full access to Barnaby. There is no
secondary permission check on `user_id`, `device_id`, or other context fields —
anyone with the token can supply them.

Keep the HTTP listener on a trusted network or behind an authenticated TLS
reverse proxy. Don't expose plain HTTP to the internet.

At `info` log level, Barnaby logs request IDs, device IDs, and area IDs, but not
utterances. `debug` logs the full request text.

## Troubleshooting

- **Home Assistant can't connect:** Test `GET /healthz` first to separate
  network/firewall issues from a bad bearer token on `GET /v1/status`.
- **Immediate `429` responses:** All 5 slots are busy. Wait for `Retry-After`,
  or run `!voice-stop` / `!voice-restart` in Matrix if a turn is stuck.
- **Files aren't sent:** `<sendfile>` without `<send-to>` requires
  `BARNABY_MATRIX_ROOM_ID`, and the bot must be joined to the target room.
