# Shared by openwrt/install.sh and ubuntu/install.sh (sourced, not run): getting the binaries.
# Needs: REPO, TMP (a scratch dir), die, say. Each function prints the path of the file it made.

# latest_tag PREFIX → the newest release tag starting with PREFIX (host-v, v).
latest_tag() {
	curl -fsSL "https://api.github.com/repos/$REPO/releases?per_page=50" |
		grep -o '"tag_name": *"[^"]*"' | sed 's/.*"\(.*\)"/\1/' | grep "^$1" | head -1
}

# fetch_host ARCH [TAG] → fivenines-host for linux/ARCH, checksum verified (the host-v* releases).
fetch_host() {
	_tag=${2:-$(latest_tag host-v)}
	[ -n "$_tag" ] || die "no host release found; pass --host-binary"
	say "Downloading fivenines-host $_tag ($1)" >&2
	_base="https://github.com/$REPO/releases/download/$_tag"
	curl -fsSL -o "$TMP/fivenines-host" "$_base/fivenines-host-linux-$1"
	curl -fsSL -o "$TMP/SHA256SUMS" "$_base/SHA256SUMS"
	_want=$(grep " \*\?fivenines-host-linux-$1\$" "$TMP/SHA256SUMS" | cut -d' ' -f1)
	_got=$(shasum -a 256 "$TMP/fivenines-host" 2>/dev/null || sha256sum "$TMP/fivenines-host")
	[ "${_got%% *}" = "$_want" ] || die "checksum mismatch for the host binary"
	echo "$TMP/fivenines-host"
}

# fetch_go NAME ARCH [TAG] → fivenines-ble or fivenines-relay for linux/ARCH, from the newest v* release.
fetch_go() {
	_tag=${3:-$(latest_tag v)}
	[ -n "$_tag" ] || die "no release found; pass --$1-binary or --build"
	say "Downloading $1 $_tag ($2)" >&2
	_archive="${1}_${_tag#v}_linux_$2.tar.gz"
	curl -fsSL -o "$TMP/$1.tar.gz" "https://github.com/$REPO/releases/download/$_tag/$_archive" ||
		die "can't download $_archive; this release may predate $1 (try --build)"
	tar -xzf "$TMP/$1.tar.gz" -C "$TMP" "$1" || die "$_archive has no $1 (try --build)"
	echo "$TMP/$1"
}

# build_go NAME ARCH → builds cmd/NAME from this checkout (needs Go).
build_go() {
	say "Building $1 ($2)" >&2
	(cd "$HERE/../.." && CGO_ENABLED=0 GOOS=linux GOARCH=$2 go build -trimpath -ldflags "-s -w" -o "$TMP/$1" "./cmd/$1")
	echo "$TMP/$1"
}
