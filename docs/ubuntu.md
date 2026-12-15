# Five Nines on Ubuntu / Debian (systemd)

Runs the **host** (game server), the **Bluetooth LE join** service ([ble.md](ble.md)) and the plain **relay** as
systemd services that start at boot. Handy for a home server, a Raspberry Pi, or a test machine. The router
version of this is [openwrt.md](openwrt.md); the settings and ports match.

```sh
deploy/ubuntu/install.sh root@myserver                 # SSH as root, or a user with passwordless sudo
deploy/ubuntu/install.sh me@myserver --code INC-123 --no-relay
deploy/ubuntu/install.sh --help
```

It installs `bluez` (for BLE), a `fivenines` system user, the binaries in `/usr/local/bin`, three units in
`/etc/systemd/system`, and `/etc/default/fivenines`. Binaries come from
[Releases](https://github.com/moensch/fivenines-relay/releases) (the host's checksum is checked); `--build`
builds the Go ones from a checkout instead. Run it again to upgrade: `/etc/default/fivenines` is kept.

| Service | Port | |
|---|---|---|
| `fivenines-host` | 8765 | game server, status page at `/web?token=…` (the installer prints it) |
| `fivenines-relay` | 9999 | plain relay for internet play (`ws://<machine>:9999/ws`) |
| `fivenines-ble` | – | Bluetooth LE advertiser, takes the code from the host |

`amd64` and `arm64` only. The services run as `fivenines`, not root; BlueZ's D-Bus policy lets the
`bluetooth` group in, which is why the user is in it.

**Settings:** `/etc/default/fivenines` (host options incl. code and admin token, port, advertised address, Wi-Fi handed
out by BLE, relay port and secret). For a public host (rooms on demand, no fixed code) put `--public` in
`FIVENINES_HOST_ARGS` instead of `--code …`; Bluetooth then hands out the server without an incident. After a change: `sudo systemctl restart fivenines-host fivenines-ble fivenines-relay`.
**Logs:** `journalctl -u 'fivenines-*' -f`. Game logs: `/var/log/fivenines`.

## Bluetooth

Any adapter BlueZ supports with LE peripheral mode. `sudo btmgmt info` should list `le` and `advertising`.
Realtek USB adapters (TP-Link UB500 and the like) need `linux-firmware`, which Ubuntu installs by default.
`ls /sys/class/bluetooth` shows `hci0` when the adapter is there; the service retries every 5 s, so plugging it
in later works. Without a Bluetooth adapter, `--no-ble`.

If this machine isn't a Wi-Fi access point, leave `FIVENINES_WIFI` empty: the phones then join the incident on
whatever network they're already on and BLE only saves typing the code and address.

## Uninstall

```sh
sudo systemctl disable --now fivenines-host fivenines-ble fivenines-relay
sudo rm /etc/systemd/system/fivenines-*.service /usr/local/bin/fivenines-{host,ble,relay} /etc/default/fivenines
```
