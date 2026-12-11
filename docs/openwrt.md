# Run the relay on an OpenWrt router

A travel router makes a pocket-sized game server: the phones join the router's WiFi and play through the
relay running on the router itself. You don't need internet access, a laptop or a cloud server. That's
handy on a train, at a campsite, or anywhere the venue WiFi blocks phones from seeing each other.

The relay is a single static Go binary with no dependencies, so it runs on most OpenWrt routers. It uses
little memory and CPU when idle.

The example below uses a GL.iNet Opal (GL-SFT1200, MIPS, OpenWrt-based firmware). The steps are the same
on other OpenWrt routers; only the binary and a few quirks differ.

## 1. Get a binary for your router

Find the router's CPU architecture. Log in over SSH (see step 2) and run:

```sh
uname -m
```

On `mips`, you also need the byte order, because `uname -m` says `mips` for both kinds. This prints `1`
for little-endian (`mipsle`) and `2` for big-endian (`mips`):

```sh
hexdump -s 5 -n 1 -e '1/1 "%d\n"' /bin/busybox
```

| `uname -m` | Examples | Release binary | Build it yourself |
|---|---|---|---|
| `mips`, little-endian | GL-SFT1200 Opal, MediaTek MT7621/MT7628 | `linux_mipsle` | `GOARCH=mipsle GOMIPS=softfloat` |
| `aarch64` | GL-MT3000 Beryl AX, Raspberry Pi 4 | `linux_arm64` | `GOARCH=arm64` |
| `mips`, big-endian | older Atheros/QCA | – | `GOARCH=mips GOMIPS=softfloat` |
| `armv7l` | Cortex-A7/A9 routers | – | `GOARCH=arm GOARM=7` |

A wrong binary just fails to start ("Exec format error" or "syntax error"), so trying one is harmless.

Download the archive from [Releases](https://github.com/moensch/fivenines-relay/releases), or build it:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat \
  go build -trimpath -ldflags "-s -w" -o fivenines-relay ./cmd/fivenines-relay
```

`GOMIPS=softfloat` works whether or not the chip has a floating-point unit. Many router chips have none
(the Opal's reports `FPU V0.0` in `/proc/cpuinfo`), and Go's default hardfloat build can crash there.

## 2. SSH into the router

Set a root/admin password in the router's web UI first. OpenWrt's SSH server is
[Dropbear](https://matt.ucc.asn.au/dropbear/dropbear.html); routers with older firmware need two tweaks
from a current Mac or Linux client:

- **Host key:** an old Dropbear only offers `ssh-rsa`, which OpenSSH disables by default. Allow it for
  this host with `-o HostKeyAlgorithms=+ssh-rsa`.
- **Your key:** an old Dropbear doesn't understand ed25519 keys. Make an RSA key for the router:
  `ssh-keygen -t rsa -b 3072 -f ~/.ssh/id_rsa_router`.

Install the key once (asks for the router password):

```sh
ssh -o HostKeyAlgorithms=+ssh-rsa root@192.168.8.1 \
  'cat >> /etc/dropbear/authorized_keys && chmod 600 /etc/dropbear/authorized_keys' < ~/.ssh/id_rsa_router.pub
```

Then add a `~/.ssh/config` entry so plain `ssh router` works:

```
Host router
    HostName 192.168.8.1
    User root
    IdentityFile ~/.ssh/id_rsa_router
    IdentitiesOnly yes
    HostKeyAlgorithms +ssh-rsa
    PubkeyAcceptedAlgorithms +ssh-rsa
```

`192.168.8.1` is the GL.iNet default; stock OpenWrt uses `192.168.1.1`.

**Staying online while you set it up:** put the router in repeater mode (GL.iNet: *Internet → Repeater*)
and join it to your normal WiFi. Then connect your computer to the router's WiFi: you can reach the router
and still have internet through it.

## 3. Copy the files and try it

From the repo (or the unpacked release archive):

```sh
scp -O fivenines-relay router:/usr/bin/fivenines-relay
scp -O deploy/openwrt.init router:/etc/init.d/fivenines-relay
ssh router 'chmod +x /usr/bin/fivenines-relay /etc/init.d/fivenines-relay && fivenines-relay -version'
```

`scp -O` uses the old SCP protocol: Dropbear has no SFTP server, which current `scp` uses by default.

**Pick a free port.** The init script listens on `:9999` because GL.iNet firmware already uses `8080`
(its web UI backend). Check what's taken with `ssh router netstat -tln` and edit `-addr` in the init script
if needed.

## 4. Start it at boot

`deploy/openwrt.init` is a [procd](https://openwrt.org/docs/guide-developer/procd-init-scripts) service:
it starts the relay at boot, restarts it if it crashes, and sends its logs to the system log.

```sh
ssh router '/etc/init.d/fivenines-relay enable && /etc/init.d/fivenines-relay start'
curl http://192.168.8.1:9999/healthz     # {"ok":true,"players":0,"rooms":0}
ssh router 'logread -e fivenines'        # logs
```

`/etc/init.d/fivenines-relay disable` turns autostart off again.

**Keep it across firmware upgrades.** A sysupgrade only keeps files listed in `/etc/sysupgrade.conf`
(and only if you keep settings):

```sh
ssh router 'printf "%s\n" /usr/bin/fivenines-relay /etc/init.d/fivenines-relay /etc/dropbear/authorized_keys >> /etc/sysupgrade.conf'
```

## 5. Point the app at it

Phones on the router's WiFi use `ws://192.168.8.1:9999/ws` (your router's address and port). This is
plain `ws://` on the local network, so there's no certificate to set up. OpenWrt's firewall lets devices
on the router's own WiFi (the `lan` zone) reach the router on any port, so nothing to open there. Devices
on the upstream network (WAN side) are blocked, which is what you want.

No `RELAY_SECRET` is set, so anyone on the router's WiFi can use the relay. That's usually fine on your
own WiFi with a WiFi password. To require one, uncomment the `RELAY_SECRET` line in the init script and set
the same secret in the app.
