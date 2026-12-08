# fivenines-relay

Go WebSocket relay for the Five Nines iOS game (app repo `moensch/fivenines`, epic #76). Public repo: anyone can run their own relay.

- Dumb relay: rooms by game code, forwards opaque payloads. **No game rules here**; the host phone is the referee.
- `internal/relay`: `protocol.go` (frames, codes), `hub.go` (room logic, no I/O), `server.go` (HTTP/WebSocket). `cmd/fivenines-relay`: flags/env, main.
- Protocol is documented in README.md. Change both together; the app's WebSocket transport depends on it.
- Releases: tag `vX.Y.Z` on main → GoReleaser (`.goreleaser.yaml`, `Dockerfile.release`) → GitHub release + ghcr.io multi-arch image.
- Before pushing: `gofmt -l .` empty, `go vet ./...`, `go test -race ./...`. CI runs the same plus a Docker build on every PR.
- Nothing private in this repo (no company names, hosts, secrets).
