# fivenines-relay

Internet relay for **Five Nines**, a co-op shouting party game for iPhone. Phones in different places
(say, coworkers on a Zoom call) connect to the relay and play as if they were in the same room.

The relay is deliberately dumb. It keeps **rooms** keyed by the game code (`ORIGIN-123`) and forwards
messages between the phones in a room. It knows no game rules: the host phone is the referee, so game logic
exists once, in the app, and is the same for nearby and internet play. Run your own relay and point the app
at it.

One relay serves every game built on this engine (Five Nines, the farm, …): rooms are keyed by code alone and frames are
forwarded unread. The phones keep games apart (a phone of another game is refused by the host, not by the relay).

## Run it

```sh
go run ./cmd/fivenines-relay              # listens on :8080, no secret (local development)
RELAY_SECRET=change-me go run ./cmd/fivenines-relay
```

You need Go 1.27+. Check it's up: `curl localhost:8080/healthz` → `{"ok":true,"players":0,"rooms":0}`.

| Flag | Env | Default | |
|---|---|---|---|
| `-addr` | `RELAY_ADDR` | `:8080` | listen address |
| | `RELAY_SECRET` | *(none)* | shared secret the app sends; **set it on any public server** |
| `-host-grace` | `RELAY_HOST_GRACE` | `2m` | how long a room stays open after the host's socket drops |
| `-max-players` | `RELAY_MAX_PLAYERS` | `8` | players per room, host included |
| `-max-rooms` | `RELAY_MAX_ROOMS` | `1000` | rooms on this relay |
| `-debug` | `RELAY_DEBUG` | off | debug logs |

Logs are JSON lines on stdout: rooms created/closed, joins and leaves (with player ids), message counts.
Message contents are never logged.

## Tests

```sh
go test -race ./...
```

`hub_test.go` covers the room logic with fake sockets; `server_test.go` runs real WebSockets against an
in-process server. CI (`.github/workflows/ci.yml`) runs gofmt, vet, tests and a Docker build on every
pull request.

## Deploy

The relay speaks plain HTTP. Put it behind something that does HTTPS, because iOS wants `wss://`.
With Docker and [Caddy](https://caddyserver.com) (automatic certificates):

```sh
docker run -d --restart unless-stopped -p 127.0.0.1:8080:8080 -e RELAY_SECRET=change-me \
  ghcr.io/moensch/fivenines-relay:latest
```

Images are multi-arch (linux/amd64, linux/arm64), tagged `vX.Y.Z`, `X.Y` and `latest`.
Without Docker, download a binary (linux/darwin, amd64/arm64, plus linux/mipsle for routers) from
[Releases](https://github.com/moensch/fivenines-relay/releases) and run it. Or build it yourself:
`docker build -t fivenines-relay .` or `CGO_ENABLED=0 go build ./cmd/fivenines-relay`.

`deploy/Caddyfile` has the matching Caddy site (`reverse_proxy localhost:8080`, WebSockets just work).
`deploy/compose.yaml` does the same with Docker Compose.

Then set the relay URL (`wss://relay.example.com/ws`) and the secret in the app.

### On a travel router

No internet needed: run the game host on an OpenWrt router and play over its Wi-Fi.
`deploy/openwrt/install.sh root@router` installs it in one go: the host, autostart, and optionally the
Bluetooth LE join service. See [docs/openwrt.md](docs/openwrt.md) (little MIPS routers run the plain relay).
On Ubuntu/Debian: `deploy/ubuntu/install.sh root@machine` (systemd units for the host, BLE and relay;
[docs/ubuntu.md](docs/ubuntu.md)). Relay port on both: 9999.

### Bluetooth LE join

`cmd/fivenines-ble` makes a router or Linux box with a Bluetooth adapter advertise itself, so phones in range
join without a QR code. See [docs/ble.md](docs/ble.md).

## Releasing

Merge to `main`, then tag and push the tag:

```sh
git switch main && git pull
git tag v0.1.0 && git push origin v0.1.0
```

`.github/workflows/release.yml` runs [GoReleaser](https://goreleaser.com) (`.goreleaser.yaml`). It
creates the GitHub release with notes from the commits, attaches the binaries and `checksums.txt`, and
pushes the image to GHCR. Every PR runs `goreleaser check` and a snapshot build (nothing published), so a
broken release config fails there. Try it locally with
`go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean --skip=docker`.

## Protocol

One WebSocket per phone. Every frame is a JSON text frame with a `type`. App payloads are opaque bytes,
base64 in JSON (what Swift's `JSONEncoder` does with `Data`).

### Connecting

```
GET /ws?room=ORIGIN-123&player=ab12cd34ef&role=host
Authorization: Bearer <secret>
```

- `room`: game code, 1–32 letters/digits/dashes, case-insensitive (stored upper-case).
- `player`: the phone's stable player id (random per install), 1–64 of `A-Z a-z 0-9 . _ -`.
- `role=host` creates the room. Without it the room must exist. The id that created a room is its host
  for as long as the room lives, whatever role it reconnects with.
- A wrong or missing secret is refused with HTTP 401 before the upgrade.

The first frame is `welcome`, or `error` followed by close code 4000.

### Phone → relay

| Frame | |
|---|---|
| `{"type":"send","to":["p2","p3"],"data":"<base64>"}` | forward to these players in the room. Absent ids and your own id are skipped (deliver to yourself locally). |
| `{"type":"leave"}` | leave for good (✕ in the app). From the host this **closes the room**. |

### Relay → phone

| Frame | |
|---|---|
| `{"type":"welcome","room":"ORIGIN-123","me":"a","host":"h","peers":["h"]}` | you're in; `peers` = everyone else connected right now |
| `{"type":"joined","player":"b"}` | someone joined or **re**joined (same id after a drop) |
| `{"type":"left","player":"b","reason":"dropped"}` | someone's socket is gone. `dropped` = may come back; `left` = sent `leave` |
| `{"type":"msg","from":"h","data":"<base64>"}` | a message for you |
| `{"type":"closed","reason":"host_left"}` | the room is gone (`host_left`, `host_timeout`, `shutdown`); the socket closes next |
| `{"type":"error","code":"no_room","message":"…"}` | see below |

Error codes: `no_room`, `room_taken` (another host owns that code), `room_full`, `too_many` (relay full),
`bad_request` (bad room/player), `replaced`, `bad_frame`. All except `bad_frame` are followed by a close.

Close codes: `4000` rejected, `4001` room closed, `4002` replaced by a newer socket with the same id,
`4003` too slow (outbox overflow), `1000` after your own `leave`.

### Drops and rejoining

Phones lose their socket all the time (lock screen, background, mobile data):

- **Client drops**: the room gets `left` (`dropped`). The phone reconnects with the same `room` + `player`
  and everyone gets `joined` again. The game itself (heartbeats, pause, resync) is the app's job.
- **Same id connects while the old socket still looks alive**: the new socket wins. The old one gets
  `error` `replaced` and close 4002, and the room sees only one `joined` and no `left`.
- **Host drops**: the room gets `left` for the host and stays open for `host-grace`. Clients may still
  (re)join meanwhile. If the host is back in time, it gets `joined`. If not, everyone gets `closed`
  (`host_timeout`).
- **Host sends `leave`**: everyone gets `closed` (`host_left`) at once.

The relay pings every 10 s and drops sockets that don't answer. Messages from one sender arrive in order.

## License

Public domain ([The Unlicense](LICENSE)): do whatever you like with it.
