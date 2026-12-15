# fivenines-relay

Go WebSocket relay for the Five Nines iOS game (app repo `moensch/fivenines`, epic #76). Public repo: anyone can run their own relay.

- Dumb relay: rooms by game code, forwards opaque payloads. **No game rules here**; the host phone is the referee.
- `internal/relay`: `protocol.go` (frames, codes), `hub.go` (room logic, no I/O), `server.go` (HTTP/WebSocket). `cmd/fivenines-relay`: flags/env, main.
- `cmd/fivenines-ble` (+ `docs/ble.md`): Bluetooth LE join advertiser for a router running `fivenines-host` (BlueZ over D-Bus, Linux only; reads the incident code from the host's `/healthz`). Its GATT UUIDs/JSON are a contract with the app (`GLInetBLEJoin.swift`). `deploy/openwrt/` (procd, UCI) and `deploy/ubuntu/` (systemd) = init scripts/units, config, `install.sh` each (shared downloads: `deploy/fetch.sh`); `docs/openwrt.md`, `docs/ubuntu.md`. Ports: host 8765, relay on devices 9999. The host binaries (`host-v*` releases) are built in the app repo and published here.
- Protocol is documented in README.md. Change both together; the app's WebSocket transport depends on it.
- Releases: tag `vX.Y.Z` on main → GoReleaser (`.goreleaser.yaml`, `Dockerfile.release`) → GitHub release + ghcr.io multi-arch image.
- Before pushing: `gofmt -l .` empty, `go vet ./...`, `go test -race ./...`. CI runs the same plus a Docker build on every PR.
- Nothing private in this repo (no company names, hosts, secrets).
