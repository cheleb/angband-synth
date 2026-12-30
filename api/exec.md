# `angband.exec.v1`: running a command in an agent

`GET /v1/agents/{agent}/exec` (`api/openapi.yaml`) upgrades to a WebSocket with the subprotocol `angband.exec.v1`.
This page is the protocol on it. It is Angband's own: Kubernetes' exec protocol stays inside `angband-api`, which
relays between the two.

## Opening

The client asks with the command and its options as query parameters, its token in `Authorization`, and the
subprotocol in `Sec-WebSocket-Protocol: angband.exec.v1`:

```
GET /v1/agents/orca/exec?command=claude&tty=true&stdin=true&cols=120&rows=40
Authorization: Bearer …
Angband-Client: angband-cli/1.4.0
Sec-WebSocket-Protocol: angband.exec.v1
```

- The command runs in the agent's clone of its repository (the workspace if there is no clone yet), as `angband
  exec` does today.
- `harness=true` in place of `command` runs the agent's harness, by the program its image names for it.
- Anything wrong before the command starts (no such agent, a bad parameter, an expired token) is an HTTP error with a
  problem (`application/problem+json`), not an upgrade.
- The server answers with the same subprotocol. A server that answers with none, or another, doesn't speak this
  protocol: the client closes.
- A browser can't set `Authorization` on a WebSocket. It doesn't need to: the browser talks only to `angband-web`'s
  backend, which opens this WebSocket with the user's token (plan, decision 13). The page speaks this same protocol to
  `angband-web`, with one difference: a browser can't read why a WebSocket was refused, so what angband-api refuses
  before the command starts reaches the page as an `exit` frame with the problem, after the upgrade.

## Frames

Every message is a **binary** frame. Its first byte is the **channel**; the rest is the payload.

| Channel | Name | Direction | Payload |
|--------:|------|-----------|---------|
| 0 | `stdin` | client → server | bytes for the command's standard input |
| 1 | `stdout` | server → client | bytes from its standard output (and standard error, with `tty`) |
| 2 | `stderr` | server → client | bytes from its standard error (never with `tty`) |
| 3 | `resize` | client → server | JSON `{"cols": 120, "rows": 40}`: the terminal's new size (with `tty` only) |
| 4 | `exit` | server → client | JSON `{"code": 0}`: the command ended; or `{"problem": {…}}` (a problem, as in the API) when it couldn't run or the agent went away |
| 5 | `close-stdin` | client → server | empty: no more input (end of file). Further `stdin` frames are an error |

- A frame on a channel not in this table, a text frame, or a frame in the wrong direction is a protocol error: the
  receiver closes with status `1002`.
- An empty `stdin` frame is ignored; end of input is `close-stdin` only. With `tty`, end of input closes the
  terminal: the command gets a hang-up, as it would from a terminal closed.
- Without `stdin=true` in the request, the command's input is empty, and `stdin` frames are an error.
- `resize` without `tty` is ignored. A size (the first one too) applies beside the command, not before it starts: a
  command that reads its size at once may see none yet.

## Closing

- **The command ends:** the server sends `exit` last, then closes with `1000`. A client that sees the connection
  close without `exit` reports an error, not a code.
- **The client goes away** (closes, or the connection drops): the server ends the session; the command gets a hang-up
  as it would from a closed terminal.
- **The agent stops or its grant is deleted** while the command runs: `exit` with a problem (`not_found` or
  `unavailable`), then `1000`.
- **The token expires** during a session: the session goes on. Tokens are checked when it opens.

## Keeping it alive

The server sends WebSocket pings every 30 seconds; a client answers with pongs (WebSocket libraries do). Two missed
pongs close the session.

## Flow

The protocol has no flow control of its own: it relies on the WebSocket's (TCP's). A client that stops reading slows
the command's output down, as a terminal does.

## Versions

A change to this protocol is a new subprotocol, `angband.exec.v2`, offered alongside v1 until the clients move. A
client may offer both (`Sec-WebSocket-Protocol: angband.exec.v2, angband.exec.v1`); the server picks one.
