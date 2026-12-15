# Five Nines on an OpenWrt travel router

A travel router makes a pocket-sized game server: phones join the router's Wi-Fi and play through the
**Five Nines host** running on the router. No internet, laptop or cloud server needed. That's handy on a train,
at a campsite, or anywhere the venue Wi-Fi blocks phones from seeing each other. With a Bluetooth USB adapter
the router can also let phones join by themselves ([ble.md](ble.md)).

What runs on the router:

| | |
|---|---|
| `fivenines-host` | the game server: one incident, status page at `/web` (Swift, static binary, ~60 MB) |
| `fivenines-ble` | optional, Bluetooth LE join ([ble.md](ble.md), Go, ~8 MB) |

The host needs a 64-bit router (`aarch64`, e.g. GL.iNet Beryl AX / MT3000, Raspberry Pi, or `x86_64`) with about
30 MB RAM free and 100 MB flash. Little MIPS routers (GL.iNet Opal) can only run the plain relay: see
[the end](#little-mips-routers-the-plain-relay).

## Quick start

On OpenWrt 24 or later, with SSH access (key or password) and the router online (it downloads packages):

```sh
deploy/openwrt/install.sh root@192.168.1.1                 # or: root@openwrt, root@router, ...
deploy/openwrt/install.sh root@192.168.1.1 --code INC-123  # pick the incident code
deploy/openwrt/install.sh root@192.168.1.1 --no-ble        # no Bluetooth
```

It checks the router, installs the Bluetooth packages, downloads the binaries from
[Releases](https://github.com/moensch/fivenines-relay/releases) (checksum checked), installs both services,
enables them at boot and prints what to type into the phones. Run it again to upgrade: binaries and init scripts
are replaced, `/etc/config/fivenines` is kept. Options: `install.sh --help`.

Then, in the app: join the router's Wi-Fi and enter the code, or let BLE do it. The router's status page is
`http://<router>:8765/web?token=<admin_token>` (the installer prints it).

**Settings** live in `/etc/config/fivenines` (code, port, admin token, BLE name, the Wi-Fi handed out by BLE; by
default the first enabled access point in `/etc/config/wireless`). After a change:
`/etc/init.d/fivenines-host restart; /etc/init.d/fivenines-ble restart`.

**Two addresses?** A router that is also a Wi-Fi client of another network (travel mode) has one address on the
uplink (say `10.0.1.80`) and one for its own Wi-Fi (`192.168.1.1`). Phones need the second. The services use the
address of the OpenWrt network named in `option network` (default `lan`, what `uci show wireless` lists as
the `network` of your access point); set `option advertise` to pin an address or a URL by hand.

**Logs:** `logread -e fivenines`. Game logs are in `/tmp/fivenines/logs` (RAM, gone at reboot, so the flash
isn't worn).

**Firmware upgrades:** the installer adds the files to `/etc/sysupgrade.conf`, so they survive a sysupgrade that
keeps settings. Packages (`bluez`, the kernel modules) don't; run `install.sh` again.

## What the Bluetooth part needs

`install.sh` does all of this. Here is the list, for when something doesn't work:

1. **Packages:** `bluez-daemon bluez-utils kmod-bluetooth kmod-btusb` (OpenWrt 25 uses `apk add`, older
   releases `opkg install`). `bluez-daemon` brings D-Bus.
2. **Adapter firmware.** The common TP-Link UB500 / UB400-class adapters (USB `2357:0604`) are Realtek RTL8761B
   and don't work without their firmware: package `rtl8761bu-firmware`
   (`/lib/firmware/rtl_bt/rtl8761bu_{fw,config}.bin`). Other chips need their own package; see
   `apk search '*-firmware'`. Check what you have with `lsusb`.
3. **`bluetoothd` enabled:** `/etc/init.d/bluetoothd enable && /etc/init.d/bluetoothd start`.
4. **Replug the adapter**, or reboot the router once, if `ls /sys/class/bluetooth` stays empty after the install.
   The modules and the firmware are only looked at when the adapter appears.
5. `dmesg | grep -i bluetooth` should say `RTL: fw version …` and no errors; `btmgmt info` should list `le` and
   `advertising` among the supported settings.

## SSH to the router

Set a root password in the router's web UI first. Current OpenWrt (Dropbear 2022+) works with any recent SSH
client and an ed25519 key: `ssh-copy-id root@192.168.1.1`. `192.168.1.1` is OpenWrt's default address, GL.iNet's
stock firmware uses `192.168.8.1`.

Old firmware (GL.iNet's own firmware before 4.x) has an old Dropbear: it only offers an `ssh-rsa` host key and
doesn't know ed25519 keys. Make an RSA key (`ssh-keygen -t rsa -b 3072 -f ~/.ssh/id_rsa_router`) and tell the
installer: `SSH_OPTS="-o HostKeyAlgorithms=+ssh-rsa -o PubkeyAcceptedAlgorithms=+ssh-rsa -i ~/.ssh/id_rsa_router"`.
The installer never uses `scp` (Dropbear has no SFTP); it streams files through `ssh`.

**Staying online while you set it up:** put the router in repeater mode (GL.iNet: *Internet → Repeater*) and
join your normal Wi-Fi. Then connect your computer to the router's Wi-Fi: you reach the router and still have
internet through it.

## Phones and the firewall

Devices on the router's own Wi-Fi (the `lan` zone) can reach the router on any port, so there's nothing to open.
Devices on the upstream network (WAN side) are blocked, which is what you want. The host listens on 8765.

The admin token protects the status page's buttons (start, reset, close). Anyone on the Wi-Fi can still *play*,
which is the idea; put a password on the Wi-Fi.

## Install by hand

For the curious, or a router the script doesn't like: it comes down to these files.

```sh
# on your computer (arm64 shown); host-v* and v* are the release tags
curl -LO https://github.com/moensch/fivenines-relay/releases/download/host-v0.4.1/fivenines-host-linux-arm64
ssh root@router 'cat > /usr/bin/fivenines-host && chmod +x /usr/bin/fivenines-host' < fivenines-host-linux-arm64
ssh root@router 'cat > /etc/init.d/fivenines-host && chmod +x /etc/init.d/fivenines-host' < deploy/openwrt/fivenines-host.init
ssh root@router 'cat > /etc/config/fivenines' < deploy/openwrt/fivenines.config
ssh root@router '/etc/init.d/fivenines-host enable && /etc/init.d/fivenines-host start'
curl http://192.168.1.1:8765/healthz
```

The BLE service is the same with `fivenines-ble` and `fivenines-ble.init`, after the Bluetooth packages above.

## Little MIPS routers: the plain relay

The host is Swift and has no MIPS build. A little router (GL.iNet Opal GL-SFT1200, MT7621/MT7628, `uname -m`
says `mips`) can still run the Go **relay**, which forwards between phones and needs one of them to host the game
(the app's internet mode). It's one static binary with no dependencies.

| `uname -m` | Examples | Release binary | Build it yourself |
|---|---|---|---|
| `mips`, little-endian | GL-SFT1200 Opal, MT7621/MT7628 | `linux_mipsle` | `GOARCH=mipsle GOMIPS=softfloat` |
| `aarch64` | GL-MT3000 Beryl AX | `linux_arm64` | `GOARCH=arm64` |
| `mips`, big-endian | older Atheros/QCA | – | `GOARCH=mips GOMIPS=softfloat` |

`mips` is both byte orders; `hexdump -s 5 -n 1 -e '1/1 "%d\n"' /bin/busybox` prints `1` for little-endian. A wrong
binary just fails with "Exec format error". `GOMIPS=softfloat` matters: many router chips have no FPU and Go's
default build can crash there.

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -trimpath -ldflags "-s -w" -o fivenines-relay ./cmd/fivenines-relay
ssh root@router 'cat > /usr/bin/fivenines-relay && chmod +x /usr/bin/fivenines-relay' < fivenines-relay
ssh root@router 'cat > /etc/init.d/fivenines-relay && chmod +x /etc/init.d/fivenines-relay' < deploy/openwrt/fivenines-relay.init
ssh root@router '/etc/init.d/fivenines-relay enable && /etc/init.d/fivenines-relay start'
curl http://192.168.8.1:9999/healthz     # {"ok":true,"players":0,"rooms":0}
```

The init script listens on `:9999` because GL.iNet's stock firmware already uses 8080. Check what's taken with
`netstat -tln` and edit `-addr` if needed. In the app, the relay is `ws://192.168.8.1:9999/ws`. Without
`RELAY_SECRET`, anyone on the Wi-Fi can use it; uncomment the line in the init script to require one.
