#!/bin/sh
# Installs (or upgrades) the Five Nines host and the Bluetooth LE join service on an OpenWrt router.
# Run it on your computer; it talks to the router over SSH. Safe to run again: binaries and init
# scripts are replaced, /etc/config/fivenines is kept.   docs/openwrt.md
set -eu

REPO=moensch/fivenines-relay
HERE=$(cd "$(dirname "$0")" && pwd)

usage() {
	cat <<USAGE
usage: install.sh [user@]router [options]

  --code INC-123        incident code (first install only; default INC-666)
  --no-ble              host only: no Bluetooth packages, no advertiser
  --host-version TAG    host release to install, e.g. host-v0.4.1 (default: the latest host-v*)
  --ble-version TAG     BLE release to install, e.g. v0.3.0 (default: the latest v*)
  --host-binary FILE    use this fivenines-host binary (right architecture) instead of downloading
  --ble-binary FILE     use this fivenines-ble binary instead of downloading
  --build-ble           build fivenines-ble from this checkout (needs Go) instead of downloading
  --firmware PKG        Bluetooth firmware package (default: picked from the USB adapter)
  --force-config        overwrite /etc/config/fivenines

Environment: SSH_OPTS for extra ssh options, e.g. SSH_OPTS="-o HostKeyAlgorithms=+ssh-rsa" for old firmware.
USAGE
	exit "${1:-0}"
}

die() { echo "error: $*" >&2; exit 1; }
say() { echo "==> $*"; }

TARGET=""
CODE=INC-666
BLE=1
HOST_VERSION=""
BLE_VERSION=""
HOST_BINARY=""
BLE_BINARY=""
BUILD_BLE=0
FIRMWARE=""
FORCE_CONFIG=0
while [ $# -gt 0 ]; do
	case "$1" in
	-h | --help) usage ;;
	--code) CODE=$2; shift ;;
	--no-ble) BLE=0 ;;
	--host-version) HOST_VERSION=$2; shift ;;
	--ble-version) BLE_VERSION=$2; shift ;;
	--host-binary) HOST_BINARY=$2; shift ;;
	--ble-binary) BLE_BINARY=$2; shift ;;
	--build-ble) BUILD_BLE=1 ;;
	--firmware) FIRMWARE=$2; shift ;;
	--force-config) FORCE_CONFIG=1 ;;
	-*) echo "unknown option $1" >&2; usage 1 ;;
	*) [ -z "$TARGET" ] || usage 1; TARGET=$1 ;;
	esac
	shift
done
[ -n "$TARGET" ] || usage 1

# shellcheck disable=SC2086 # SSH_OPTS is a list of options on purpose
r() { ssh -o ConnectTimeout=10 ${SSH_OPTS:-} "$TARGET" "$@"; }
# Dropbear has no SFTP, so no scp: stream the file through ssh. put FILE REMOTE-PATH [MODE]
put() {
	r "cat > '$2.new' && chmod ${3:-755} '$2.new' && mv '$2.new' '$2'" <"$1"
}

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

say "Checking $TARGET"
r '. /etc/openwrt_release 2>/dev/null && echo "$DISTRIB_DESCRIPTION"' || die "can't ssh in, or this isn't OpenWrt"
MACHINE=$(r uname -m)
case "$MACHINE" in
aarch64) ARCH=arm64 ;;
x86_64) ARCH=amd64 ;;
*) die "the host runs on aarch64 and x86_64 routers, this one is $MACHINE. MIPS routers can run the plain relay: docs/openwrt.md" ;;
esac
if r 'command -v apk >/dev/null'; then PKG=apk; else PKG=opkg; fi

# ---- binaries ----

# shellcheck source=../fetch.sh
. "$HERE/../fetch.sh"
[ -n "$HOST_BINARY" ] || HOST_BINARY=$(fetch_host "$ARCH" "$HOST_VERSION")
if [ "$BLE" = 1 ] && [ -z "$BLE_BINARY" ]; then
	if [ "$BUILD_BLE" = 1 ]; then
		BLE_BINARY=$(build_go fivenines-ble "$ARCH")
	else
		BLE_BINARY=$(fetch_go fivenines-ble "$ARCH" "$BLE_VERSION")
	fi
fi

# ---- Bluetooth packages ----

if [ "$BLE" = 1 ]; then
	if [ -z "$FIRMWARE" ]; then
		# USB vendor 2357 = TP-Link, 0bda = Realtek: the RTL8761B family needs its firmware file.
		ids=$(r 'cat /sys/bus/usb/devices/*/idVendor 2>/dev/null' | tr '\n' ' ')
		case " $ids" in *" 2357 "* | *" 0bda "*) FIRMWARE=rtl8761bu-firmware ;; esac
	fi
	say "Installing Bluetooth packages ($PKG): bluez-daemon bluez-utils kmod-bluetooth kmod-btusb ${FIRMWARE}"
	if [ "$PKG" = apk ]; then
		r "apk update >/dev/null && apk add bluez-daemon bluez-utils kmod-bluetooth kmod-btusb $FIRMWARE"
	else
		r "opkg update >/dev/null && opkg install bluez-daemon bluez-utils kmod-bluetooth kmod-btusb $FIRMWARE"
	fi
	[ -n "$FIRMWARE" ] || echo "    no known adapter found on USB: plug it in, or pass --firmware PKG for its firmware"
	# bluetoothd's Battery plugin reads the connecting phone's Battery service, an iPhone answers "insufficient
	# authentication", and BlueZ then drops the phone (docs/ble.md). Run it without that plugin.
	r "grep -q -- '-P battery' /etc/init.d/bluetoothd || sed -i 's|\"\$PROG\" -n|\"\$PROG\" -n -P battery|' /etc/init.d/bluetoothd"
	r 'modprobe btusb 2>/dev/null; /etc/init.d/bluetoothd enable; /etc/init.d/bluetoothd restart' || true
fi

# ---- files ----

say "Installing the host and the init scripts"
if r '[ -x /usr/bin/glinet_ble_join ]'; then
	echo "    removing the old glinet_ble_join prototype"
	r '/etc/init.d/fivenines-ble stop 2>/dev/null; killall glinet_ble_join 2>/dev/null; rm -f /usr/bin/glinet_ble_join' || true
fi
r '/etc/init.d/fivenines-host stop 2>/dev/null; /etc/init.d/fivenines-ble stop 2>/dev/null; true'
put "$HOST_BINARY" /usr/bin/fivenines-host
r 'rm -f /usr/bin/fivenines-host-linux-*' # the name the manual setup used
put "$HERE/fivenines-host.init" /etc/init.d/fivenines-host
FILES="/usr/bin/fivenines-host /etc/init.d/fivenines-host /etc/config/fivenines"
if [ "$BLE" = 1 ]; then
	put "$BLE_BINARY" /usr/bin/fivenines-ble
	put "$HERE/fivenines-ble.init" /etc/init.d/fivenines-ble
	FILES="$FILES /usr/bin/fivenines-ble /etc/init.d/fivenines-ble"
fi

if [ "$FORCE_CONFIG" = 1 ] || ! r '[ -f /etc/config/fivenines ]'; then
	say "Writing /etc/config/fivenines"
	TOKEN=$(LC_ALL=C tr -dc 'a-z0-9' </dev/urandom | head -c 12 || true)
	sed -e "s/option code 'INC-666'/option code '$CODE'/" \
		-e "s/option admin_token ''/option admin_token '$TOKEN'/" \
		-e "s/option ble '1'/option ble '$BLE'/" "$HERE/fivenines.config" |
		r 'cat > /etc/config/fivenines'
else
	echo "    keeping the existing /etc/config/fivenines (--force-config replaces it)"
fi

# A sysupgrade keeps only what is listed here.
for f in $FILES; do
	r "grep -qxF '$f' /etc/sysupgrade.conf 2>/dev/null || echo '$f' >> /etc/sysupgrade.conf"
done

# ---- go ----

say "Starting"
r '/etc/init.d/fivenines-host enable && /etc/init.d/fivenines-host restart'
[ "$BLE" = 1 ] && r '/etc/init.d/fivenines-ble enable && /etc/init.d/fivenines-ble restart'
sleep 3

ADDR=$(r '. /lib/functions/network.sh; network_get_ipaddr ip "$(uci -q get fivenines.main.network || echo lan)"; echo $ip')
PORT=$(r "uci -q get fivenines.main.port || echo 8765")
HEALTH=$(r "wget -qO- http://127.0.0.1:$PORT/healthz" || true)
[ -n "$HEALTH" ] || die "the host doesn't answer on port $PORT; see: ssh $TARGET logread -e fivenines"
echo "    host:   $HEALTH"
echo "    phones: ws://$ADDR:$PORT   status page: http://$ADDR:$PORT/web?token=$(r 'uci -q get fivenines.main.admin_token')"
if [ "$BLE" = 1 ]; then
	if r 'ls /sys/class/bluetooth 2>/dev/null | grep -q hci'; then
		echo "    ble:    $(r 'logread -e fivenines-ble | grep advertising | tail -1' | sed 's/.*advertising/advertising/')"
	else
		echo "    ble:    no Bluetooth adapter yet. Plug it in (unplug and replug if it was in already); if it still"
		echo "            doesn't show up, reboot the router once so the new modules and firmware load."
	fi
fi
say "Done. Logs: ssh $TARGET logread -e fivenines   Settings: /etc/config/fivenines"
