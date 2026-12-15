#!/bin/sh
# Installs (or upgrades) the Five Nines host, the Bluetooth LE join service and the relay on Ubuntu/Debian
# (systemd, amd64 or arm64), as services that start at boot. Run it on your computer; it talks to the machine
# over SSH (as root, or a user with passwordless sudo). Safe to run again: binaries and units are replaced,
# /etc/default/fivenines is kept.   docs/ubuntu.md
set -eu

REPO=moensch/fivenines-relay
HERE=$(cd "$(dirname "$0")" && pwd)

usage() {
	cat <<USAGE
usage: install.sh [user@]machine [options]

  --code INC-123        incident code (first install only; default INC-666)
  --advertise ADDR      where phones connect, e.g. 192.168.1.20 (default: this machine's LAN address)
  --no-host --no-ble --no-relay   leave a service out
  --host-version TAG    host release, e.g. host-v0.4.1 (default: the latest host-v*)
  --version TAG         ble + relay release, e.g. v0.3.0 (default: the latest v*)
  --host-binary FILE    use this fivenines-host binary instead of downloading
  --build               build fivenines-ble and fivenines-relay from this checkout (needs Go)
  --force-config        overwrite /etc/default/fivenines

Environment: SSH_OPTS for extra ssh options.
USAGE
	exit "${1:-0}"
}

die() { echo "error: $*" >&2; exit 1; }
say() { echo "==> $*"; }

TARGET=""
CODE=INC-666
ADVERTISE=""
HOST=1
BLE=1
RELAY=1
HOST_VERSION=""
VERSION=""
HOST_BINARY=""
BUILD=0
FORCE_CONFIG=0
while [ $# -gt 0 ]; do
	case "$1" in
	-h | --help) usage ;;
	--code) CODE=$2; shift ;;
	--advertise) ADVERTISE=$2; shift ;;
	--no-host) HOST=0 ;;
	--no-ble) BLE=0 ;;
	--no-relay) RELAY=0 ;;
	--host-version) HOST_VERSION=$2; shift ;;
	--version) VERSION=$2; shift ;;
	--host-binary) HOST_BINARY=$2; shift ;;
	--build) BUILD=1 ;;
	--force-config) FORCE_CONFIG=1 ;;
	-*) echo "unknown option $1" >&2; usage 1 ;;
	*) [ -z "$TARGET" ] || usage 1; TARGET=$1 ;;
	esac
	shift
done
[ -n "$TARGET" ] || usage 1

# shellcheck disable=SC2086 # SSH_OPTS is a list of options on purpose
r() { ssh -o ConnectTimeout=10 ${SSH_OPTS:-} "$TARGET" "$@"; }
SUDO=""
# put FILE REMOTE-PATH [MODE]
put() {
	r "$SUDO sh -c 'cat > \"$2.new\" && chmod ${3:-755} \"$2.new\" && mv \"$2.new\" \"$2\"'" <"$1"
}

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

say "Checking $TARGET"
r '. /etc/os-release && echo "$PRETTY_NAME"' || die "can't ssh in"
r 'command -v systemctl >/dev/null && command -v apt-get >/dev/null' || die "needs systemd and apt (Ubuntu, Debian, Raspberry Pi OS)"
[ "$(r id -u)" = 0 ] || { SUDO="sudo -n"; r "$SUDO true" || die "not root, and sudo asks for a password"; }
case $(r uname -m) in
x86_64) ARCH=amd64 ;;
aarch64) ARCH=arm64 ;;
*) die "amd64 and arm64 only" ;;
esac

# ---- binaries ----

# shellcheck source=../fetch.sh
. "$HERE/../fetch.sh"
[ "$HOST" = 0 ] || [ -n "$HOST_BINARY" ] || HOST_BINARY=$(fetch_host "$ARCH" "$HOST_VERSION")
get_go() { if [ "$BUILD" = 1 ]; then build_go "$1" "$ARCH"; else fetch_go "$1" "$ARCH" "$VERSION"; fi; }
BLE_BINARY=""
RELAY_BINARY=""
[ "$BLE" = 0 ] || BLE_BINARY=$(get_go fivenines-ble)
[ "$RELAY" = 0 ] || RELAY_BINARY=$(get_go fivenines-relay)

# ---- system ----

if [ "$BLE" = 1 ]; then
	say "Installing bluez"
	r "$SUDO env DEBIAN_FRONTEND=noninteractive apt-get install -y bluez >/dev/null"
	# bluetoothd's Battery plugin reads the connecting phone's Battery service, an iPhone answers "insufficient
	# authentication", and BlueZ then drops the phone (docs/ble.md). Run it without that plugin.
	bluetoothd=$(r 'ls /usr/libexec/bluetooth/bluetoothd /usr/lib/bluetooth/bluetoothd 2>/dev/null | head -1')
	[ -z "$bluetoothd" ] || { r "$SUDO mkdir -p /etc/systemd/system/bluetooth.service.d"; put /dev/stdin /etc/systemd/system/bluetooth.service.d/fivenines.conf 644 <<DROPIN
[Service]
ExecStart=
ExecStart=$bluetoothd --noplugin=battery
DROPIN
	}
	r "$SUDO systemctl daemon-reload && $SUDO systemctl enable bluetooth && $SUDO systemctl restart bluetooth"
fi
r "id fivenines >/dev/null 2>&1 || $SUDO useradd --system --no-create-home --shell /usr/sbin/nologin fivenines"
[ "$BLE" = 0 ] || r "$SUDO usermod -aG bluetooth fivenines"

say "Installing binaries and units"
UNITS=""
r "$SUDO systemctl stop fivenines-host fivenines-ble fivenines-relay 2>/dev/null; true"
if [ "$HOST" = 1 ]; then put "$HOST_BINARY" /usr/local/bin/fivenines-host; UNITS="$UNITS fivenines-host"; fi
if [ "$BLE" = 1 ]; then put "$BLE_BINARY" /usr/local/bin/fivenines-ble; UNITS="$UNITS fivenines-ble"; fi
if [ "$RELAY" = 1 ]; then put "$RELAY_BINARY" /usr/local/bin/fivenines-relay; UNITS="$UNITS fivenines-relay"; fi
for u in $UNITS; do put "$HERE/$u.service" "/etc/systemd/system/$u.service" 644; done

if [ "$FORCE_CONFIG" = 1 ] || ! r '[ -f /etc/default/fivenines ]'; then
	say "Writing /etc/default/fivenines"
	[ -n "$ADVERTISE" ] || ADVERTISE=$(r "ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -1")
	[ -n "$ADVERTISE" ] || die "can't tell this machine's address; pass --advertise"
	case "$ADVERTISE" in *://* | *:*) ;; *) ADVERTISE=$ADVERTISE:8765 ;; esac # the host's default port
	case "$ADVERTISE" in *://*) RELAY_URL=$ADVERTISE ;; *) RELAY_URL=ws://$ADVERTISE ;; esac
	TOKEN=$(LC_ALL=C tr -dc 'a-z0-9' </dev/urandom | head -c 12 || true)
	sed -e "s|^FIVENINES_CODE=.*|FIVENINES_CODE=$CODE|" \
		-e "s|^FIVENINES_ADVERTISE=.*|FIVENINES_ADVERTISE=$ADVERTISE|" \
		-e "s|^FIVENINES_RELAY=.*|FIVENINES_RELAY=$RELAY_URL|" \
		-e "s|^FIVENINES_HOST_ARGS=.*|FIVENINES_HOST_ARGS=\"--admin-token $TOKEN\"|" "$HERE/fivenines.env" |
		put /dev/stdin /etc/default/fivenines 640
	r "$SUDO chgrp fivenines /etc/default/fivenines"
else
	echo "    keeping the existing /etc/default/fivenines (--force-config replaces it)"
fi

# ---- go ----

say "Starting"
r "$SUDO systemctl daemon-reload && $SUDO systemctl enable $UNITS >/dev/null 2>&1 && $SUDO systemctl restart $UNITS"
sleep 3
PORT=$(r "sed -n 's/^FIVENINES_PORT=//p' /etc/default/fivenines")
ADDR=$(r "sed -n 's/^FIVENINES_ADVERTISE=//p' /etc/default/fivenines")
for u in $UNITS; do echo "    $u: $(r "systemctl is-active $u" || true)"; done
if [ "$HOST" = 1 ]; then
	echo "    host:   $(r "curl -fsS http://127.0.0.1:$PORT/healthz" || echo 'no answer')"
	echo "    status: http://$ADDR/web?token=$(r "sed -n 's/^FIVENINES_HOST_ARGS=.*--admin-token \([a-z0-9]*\).*/\1/p' /etc/default/fivenines")"
fi
[ "$BLE" = 0 ] || echo "    ble:    $(r "journalctl -u fivenines-ble -n 20 --no-pager | grep -E 'advertising|adapter' | tail -1" | sed 's/.*msg=//')"
[ "$RELAY" = 0 ] || echo "    relay:  $(r "curl -fsS http://127.0.0.1:9999/healthz" || echo 'no answer')"
say "Done. Logs: ssh $TARGET journalctl -u 'fivenines-*'   Settings: /etc/default/fivenines"
