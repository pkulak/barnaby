# MCP endpoint

Barnaby can expose itself as a tool to another AI assistant over the
[Model Context Protocol](https://modelcontextprotocol.io/). The calling
assistant (such as LibreChat) sends a plain-language request and gets back a
text reply plus any images.

The MCP worker shares the normal provider, model, soul, working directory,
skills, and tools, with its own conversation context. Like the voice API, this
is an addition to the Matrix bot — Matrix configuration is still required, and
Matrix is used to cancel stuck requests (`!mcp-stop`) and receive messages
routed there.

## Enable the endpoint

`/mcp` shares the HTTP listener with the [voice API](voice-assistant.md), so it
needs `BARNABY_HTTP_LISTEN` and `BARNABY_HTTP_BEARER_TOKEN` in addition to its
own token:

```nix
services.barnaby.instances.barnaby = {
  environment.BARNABY_HTTP_LISTEN = "0.0.0.0:8787";
  environmentFiles = [
    /run/secrets/barnaby-env
  ];
};
```

Put both tokens in the environment file using separate random secrets:

```text
BARNABY_HTTP_BEARER_TOKEN=replace-with-a-random-secret
BARNABY_MCP_BEARER_TOKEN=replace-with-another-random-secret
```

Barnaby refuses to start if `BARNABY_MCP_BEARER_TOKEN` is set without
`BARNABY_HTTP_LISTEN`. The voice and MCP tokens don't cross over.

| Variable | Default | Description |
|---|---|---|
| `BARNABY_MCP_BEARER_TOKEN` | _(empty)_ | Bearer token for `/mcp`; setting it enables the endpoint |
| `BARNABY_MCP_SESSION_DIR` | `<tmpdir>/barnaby-mcp` | Directory for MCP Pi sessions (cleared on startup; keep separate per instance) |

## Protocol and the `ask` tool

`/mcp` speaks stateless Streamable HTTP (plain JSON responses, no SSE streams).
Authenticate with `Authorization: Bearer <BARNABY_MCP_BEARER_TOKEN>`.

Two optional headers identify the caller and select a Pi session (each up to
1 KiB of valid UTF-8, treated as opaque strings):

| Header | Description |
|---|---|
| `X-Barnaby-User` | User the calling assistant is acting for (e.g. an email address) |
| `X-Barnaby-Conversation` | Calling assistant's conversation ID |

The server exposes one tool, `ask`:

```json
{ "request": "What's on my calendar tomorrow?" }
```

`request` is required (trimmed, max 16 KiB UTF-8). The tool description is
generated at startup from the `name` and `description` frontmatter of all loaded
skills. Responses return a text block followed by an image block for each
returned image.

## Sessions, queue, and deadlines

Requests with the same session key reuse a Pi session for 30 minutes of
inactivity:

- `X-Barnaby-User` + `X-Barnaby-Conversation` when both are sent
- `X-Barnaby-User` alone when there's no conversation header
- one shared session when neither header is sent

Service restarts start every session fresh and discard pending requests.

Requests run one at a time, with up to 4 queued behind the active one. Each
request has a 5-minute deadline (including queue wait), so set the client
timeout to at least 5 minutes. Client disconnect cancels the queued or active
turn; `!mcp-stop` in Matrix aborts the active request while leaving queued ones
alone.

## Files and Matrix delivery

- `<sendfile>/absolute/path</sendfile>` returns the file to the calling
  assistant as MCP image content (PNG, JPEG, GIF, or WebP up to 10 MiB; other
  file types aren't supported by MCP clients). Uploads are one-way — clients
  can't pass files into `ask`, though public URLs work.
- `<send-to>ROOM_ID</send-to>` sends the reply and any files to that Matrix room
  and returns a short acknowledgement to the calling assistant.

## Security and privacy

Treat `BARNABY_MCP_BEARER_TOKEN` as full access to Barnaby. `X-Barnaby-User` and
`X-Barnaby-Conversation` are trusted as sent — anyone with the token can claim
to be any user and continue their recent session.

Keep the endpoint on a trusted network or behind an authenticated TLS reverse
proxy. Don't expose plain HTTP to the internet.

**Reverse proxy note:** The MCP SDK rejects requests arriving on loopback with a
non-loopback `Host` header (`403 Forbidden`) for DNS rebinding protection. If a
reverse proxy on the same host forwards to `127.0.0.1`, send a loopback `Host`
header (such as `localhost:8787`) to `/mcp`.

At `info` log level, Barnaby logs the user and conversation headers, not the
request text. `debug` logs the full request text.

## LibreChat example

Add Barnaby under `mcpServers` in `librechat.yaml`:

```yaml
mcpServers:
  barnaby:
    type: streamable-http
    url: http://barnaby.example.test:8787/mcp
    headers:
      Authorization: 'Bearer ${BARNABY_MCP_BEARER_TOKEN}'
      X-Barnaby-User: '{{LIBRECHAT_USER_EMAIL}}'
      X-Barnaby-Conversation: '{{LIBRECHAT_BODY_CONVERSATIONID}}'
    timeout: 300000
    requiresOAuth: false
```

Set `BARNABY_MCP_BEARER_TOKEN` in LibreChat's environment. Each LibreChat
conversation then gets its own Barnaby session.
