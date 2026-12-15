// fivenines-ble advertises a Five Nines host over Bluetooth LE so a phone can join without typing a code or
// scanning a QR: it reads the join record (incident code, relay address, Wi-Fi name and password) from a GATT
// characteristic and goes on like after a scan. Linux with BlueZ only (docs/ble.md).
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
)

var version = "dev" // set with -ldflags "-X main.version=..."

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	var (
		hostURL = flag.String("host", env("FIVENINES_HOST", "http://127.0.0.1:8765"), "fivenines-host to take the incident code from (env FIVENINES_HOST); empty = use -code only")
		code    = flag.String("code", env("FIVENINES_CODE", ""), "pin the incident code instead of asking the host (env FIVENINES_CODE)")
		relay   = flag.String("relay", env("FIVENINES_RELAY", ""), "where phones connect, e.g. ws://192.168.1.1:8765 (env FIVENINES_RELAY)")
		wifi    = flag.String("wifi", env("FIVENINES_WIFI", ""), "Wi-Fi name phones join first (env FIVENINES_WIFI)")
		wpw     = flag.String("wpw", "", "Wi-Fi password; prefer env FIVENINES_WPW, flags show up in ps")
		name    = flag.String("name", env("FIVENINES_BLE_NAME", ""), "BLE name (env FIVENINES_BLE_NAME; default FN-<last 4 hex of the adapter address>, short on purpose: see docs/ble.md)")
		adapter = flag.String("adapter", env("FIVENINES_BLE_ADAPTER", "hci0"), "BlueZ adapter (env FIVENINES_BLE_ADAPTER)")
		refresh = flag.Duration("refresh", 0, "also re-register the advertisement this often (0 = only when BlueZ drops it)")
		debug   = flag.Bool("debug", os.Getenv("FIVENINES_DEBUG") != "", "debug logs")
		showVer = flag.Bool("version", false, "print the version and exit")
	)
	flag.Parse()
	if *showVer {
		fmt.Println(version)
		return
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	password := *wpw
	if password == "" {
		password = os.Getenv("FIVENINES_WPW")
	}
	if *relay == "" {
		fatal("no relay address: pass -relay ws://<this machine>:<port> (or FIVENINES_RELAY)")
	}
	if *code == "" && *hostURL == "" {
		fatal("no incident code: pass -host or -code")
	}
	src := newSource(joinInfo{Code: *code, Relay: *relay, WiFi: *wifi, WPW: password}, strings.TrimRight(*hostURL, "/"))

	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		fatal("system D-Bus: " + err.Error())
	}
	defer conn.Close()

	p := newPeripheral(conn, adapterPathFor(*adapter), *name, src)
	if p.name == "" {
		addr, err := p.adapterAddress()
		if err != nil {
			fatal(fmt.Sprintf("adapter %s: %v (is bluetoothd running and a Bluetooth USB adapter plugged in?)", *adapter, err))
		}
		p.name = "FN-" + strings.ToUpper(strings.ReplaceAll(addr, ":", ""))[max(0, len(strings.ReplaceAll(addr, ":", ""))-4):]
	}
	if err := p.watchBluez(); err != nil {
		fatal("watch bluetoothd: " + err.Error())
	}
	if err := p.start(); err != nil {
		fatal(err.Error())
	}
	defer p.stop()
	slog.Info("advertising", "name", p.name, "adapter", *adapter, "service", serviceUUID, "version", version)
	if password != "" {
		slog.Warn("the Wi-Fi password is readable by any phone in range that connects")
	}

	var tick <-chan time.Time
	if *refresh > 0 {
		t := time.NewTicker(*refresh)
		defer t.Stop()
		tick = t.C
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	for {
		select {
		case <-stop:
			slog.Info("stopping")
			return
		case <-p.bluezGone:
			// bluetoothd restarted and forgot us; exit so the init system starts a fresh process.
			slog.Error("bluetoothd went away, exiting")
			p.stop()
			os.Exit(1)
		case <-p.disconnected:
			time.Sleep(time.Second) // let the phone hang up first
			slog.Info("a phone is done, advertising again")
			if err := p.advertise(); err != nil {
				slog.Error("re-advertise", "err", err)
			}
		case <-p.released:
			slog.Info("BlueZ dropped the advertisement, registering it again")
			time.Sleep(time.Second)
			if err := p.advertise(); err != nil {
				slog.Error("re-advertise", "err", err)
			}
		case <-tick:
			slog.Debug("refresh")
			if err := p.advertise(); err != nil {
				slog.Error("re-advertise", "err", err)
			}
		}
	}
}

func fatal(msg string) {
	slog.Error(msg)
	os.Exit(1)
}
