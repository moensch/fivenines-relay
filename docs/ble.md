# Bluetooth LE join (`fivenines-ble`)

A travel router with a Bluetooth USB adapter can advertise itself, so a phone in range joins without a QR
code: it reads the incident code, the relay address and the Wi-Fi name and password, joins the Wi-Fi and the
incident. `cmd/fivenines-ble` is the advertiser. It runs next to `fivenines-host` on the router (Linux with
BlueZ; set-up: [openwrt.md](openwrt.md)).

```
phone ──BLE advert (service UUID)──▶ fivenines-ble ──D-Bus──▶ bluetoothd ──▶ USB adapter
phone ──GATT read──▶ fivenines-ble ──GET /healthz──▶ fivenines-host   (the code is read live)
```

## Contract with the app

| | UUID |
|---|---|
| Five Nines join service (in the advertisement) | `8f4f2c10-6f53-4c4e-9ca3-8e9555d04101` |
| Join record (read-only characteristic, UTF-8 JSON) | `8f4f2c11-6f53-4c4e-9ca3-8e9555d04101` |

```json
{"code":"INC-666","relay":"ws://192.168.1.1:8765","wifi":"fivenines","wpw":"secret"}
```

The fields are those of a [`fivenines://` join link](https://github.com/moensch/fivenines/blob/main/docs/join-links.md);
the app builds a link from the record and goes on like after a QR scan.

The beacon advertises the Five Nines service UUID and its record has no `gameName`, which means `fivenines`: an app of
another game ignores it. A router for another game would need its own UUID and a `gameName` in the record.

- **The app looks for the service UUID**, not the name. The name (`FN-<last 4 hex of the adapter
  address>`, or `ble_name`) is only a label, so two routers in one room can be told apart. Keep it short (8
  characters or fewer): the advertisement is 31 bytes, the 128-bit UUID and flags take 21, and BlueZ older than
  about 5.7x (Ubuntu 22.04) has no scan response for the name, so a longer name is silently dropped.
- **The code is read at every read.** `fivenines-ble` asks the host (`GET /healthz`, first incident) when a phone
  reads, so a new incident code shows up with no restart. If the host doesn't answer, it serves the last code it
  saw; with no code at all the read fails. `-code` pins one instead.
- **A public host** (`fivenines-host --public`, rooms on demand) has no code to give, so its record has an empty
  `code`: like a join link without one, it only adds the server (and joins the Wi-Fi); the person hosts or joins
  from the start screen.
- **Not private.** Anyone in Bluetooth range can read the Wi-Fi password. That is the point (no typing), and fine
  for a party router with a throwaway password. Don't point it at a Wi-Fi you care about.

## Run it by hand

```sh
fivenines-ble -host http://127.0.0.1:8765 -relay ws://192.168.1.1:8765 -wifi fivenines
FIVENINES_WPW=secret fivenines-ble ...     # the password: env, not a flag (flags show in ps)
```

| Flag | Env | Default | |
|---|---|---|---|
| `-host` | `FIVENINES_HOST` | `http://127.0.0.1:8765` | host to take the code from |
| `-code` | `FIVENINES_CODE` | *(from host)* | pin the code |
| `-relay` | `FIVENINES_RELAY` | **required** | where phones connect |
| `-wifi` / | `FIVENINES_WIFI` / `FIVENINES_WPW` | | Wi-Fi handed to phones |
| `-name` | `FIVENINES_BLE_NAME` | `FN-<addr>` | BLE name (8 characters or fewer) |
| `-adapter` | `FIVENINES_BLE_ADAPTER` | `hci0` | BlueZ adapter |
| `-refresh` | | `0` | also re-register the advertisement this often |

It powers the adapter on if it was off and puts that back when it stops. If BlueZ drops the advertisement it
registers it again; if `bluetoothd` restarts it exits so the init system starts it afresh.

## Other Linux (Ubuntu, Debian, Raspberry Pi OS)

Needs `bluez` (`sudo apt install bluez`; `bluetooth.service` running) and an adapter that supports LE
peripheral mode. Check with `sudo btmgmt info` (`le` and `advertising` among the supported settings). Then run
the binary as root next to `fivenines-host`. Realtek USB adapters (TP-Link UB500 and friends) need
`linux-firmware`, which Ubuntu ships.

## Troubleshooting

- `adapter hci0: …` at start: no adapter. `ls /sys/class/bluetooth`, `dmesg | grep -i bluetooth`. On OpenWrt
  that means a missing `kmod-btusb` or the adapter's firmware package ([openwrt.md](openwrt.md)).
- Phone sees nothing: `logread -e fivenines-ble` should say `advertising`. Scan from a Mac or an app like nRF
  Connect and look for the service UUID.
- Phone connects but the read fails: the log says `read refused`; usually the host isn't running or has no
  incident (a `--public` host lists none).
