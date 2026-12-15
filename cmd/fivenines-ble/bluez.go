package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

// The Five Nines BLE join service (docs/ble.md). The iPhone app has the same two UUIDs.
const (
	serviceUUID  = "8f4f2c10-6f53-4c4e-9ca3-8e9555d04101"
	joinInfoUUID = "8f4f2c11-6f53-4c4e-9ca3-8e9555d04101"
)

const (
	bluezName   = "org.bluez"
	appPath     = dbus.ObjectPath("/ch/moens/fivenines/ble")
	servicePath = dbus.ObjectPath("/ch/moens/fivenines/ble/service0")
	charPath    = dbus.ObjectPath("/ch/moens/fivenines/ble/service0/char0")
	advertPath  = dbus.ObjectPath("/ch/moens/fivenines/ble/advertisement0")

	ifaceService = "org.bluez.GattService1"
	ifaceChar    = "org.bluez.GattCharacteristic1"
	ifaceAdvert  = "org.bluez.LEAdvertisement1"
	ifaceObjMgr  = "org.freedesktop.DBus.ObjectManager"
	ifaceAdapter = "org.bluez.Adapter1"
	ifaceGatt    = "org.bluez.GattManager1"
	ifaceLEAdv   = "org.bluez.LEAdvertisingManager1"
)

// peripheral is a registered GATT service plus advertisement on one BlueZ adapter.
type peripheral struct {
	conn    *dbus.Conn
	adapter dbus.BusObject
	name    string
	src     *source

	// released fires when BlueZ drops the advertisement (its timeout, the controller ending the set).
	released chan struct{}
	// bluezGone fires when bluetoothd leaves the bus: everything registered with it is lost.
	bluezGone chan struct{}
	// disconnected fires when a phone is done with us (it read the record, or BlueZ says it disconnected): with some
	// controllers the advertising set ends when a phone connects and BlueZ doesn't start it again (kernel log:
	// "Unexpected advertising set terminated event").
	disconnected chan struct{}

	wasPowered bool
	appUp      bool
	advUp      bool
}

func newPeripheral(conn *dbus.Conn, adapterPath dbus.ObjectPath, name string, src *source) *peripheral {
	return &peripheral{
		conn:         conn,
		adapter:      conn.Object(bluezName, adapterPath),
		name:         name,
		src:          src,
		released:     make(chan struct{}, 1),
		bluezGone:    make(chan struct{}, 1),
		disconnected: make(chan struct{}, 1),
	}
}

// adapterAddress is the controller's MAC, e.g. 7C:F1:7E:91:84:F8.
func (p *peripheral) adapterAddress() (string, error) {
	var v dbus.Variant
	if err := p.adapter.Call("org.freedesktop.DBus.Properties.Get", 0, ifaceAdapter, "Address").Store(&v); err != nil {
		return "", err
	}
	s, _ := v.Value().(string)
	return s, nil
}

// nameAdapter gives an adapter that still has BlueZ's default name ("BlueZ 5.83") the BLE name, because iOS shows
// the device's own name (GAP) in preference to the advertised one. A name somebody set (a hostname) stays.
func (p *peripheral) nameAdapter() {
	var v dbus.Variant
	if err := p.adapter.Call("org.freedesktop.DBus.Properties.Get", 0, ifaceAdapter, "Alias").Store(&v); err != nil {
		return
	}
	if alias, _ := v.Value().(string); strings.HasPrefix(alias, "BlueZ") {
		if err := p.adapter.Call("org.freedesktop.DBus.Properties.Set", 0, ifaceAdapter, "Alias", dbus.MakeVariant(p.name)).Err; err != nil {
			slog.Warn("set adapter name", "err", err)
		}
	}
}

// start powers the adapter on if needed, exports the objects and registers the service and the advertisement.
func (p *peripheral) start() error {
	var v dbus.Variant
	if err := p.adapter.Call("org.freedesktop.DBus.Properties.Get", 0, ifaceAdapter, "Powered").Store(&v); err != nil {
		return fmt.Errorf("read adapter power state: %w", err)
	}
	p.wasPowered, _ = v.Value().(bool)
	if !p.wasPowered {
		if err := p.adapter.Call("org.freedesktop.DBus.Properties.Set", 0, ifaceAdapter, "Powered", dbus.MakeVariant(true)).Err; err != nil {
			return fmt.Errorf("power on adapter: %w", err)
		}
	}
	p.nameAdapter()
	if err := p.export(); err != nil {
		p.stop()
		return err
	}
	if err := p.adapter.Call(ifaceGatt+".RegisterApplication", 0, appPath, map[string]dbus.Variant{}).Err; err != nil {
		p.stop()
		return fmt.Errorf("register GATT service: %w", err)
	}
	p.appUp = true
	if err := p.advertise(); err != nil {
		p.stop()
		return err
	}
	return nil
}

// advertise (re-)registers the advertisement.
func (p *peripheral) advertise() error {
	if p.advUp {
		_ = p.adapter.Call(ifaceLEAdv+".UnregisterAdvertisement", 0, advertPath).Err
		p.advUp = false
	}
	if err := p.adapter.Call(ifaceLEAdv+".RegisterAdvertisement", 0, advertPath, map[string]dbus.Variant{}).Err; err != nil {
		return fmt.Errorf("register advertisement: %w", err)
	}
	p.advUp = true
	return nil
}

// stop unregisters everything and puts the adapter's power back the way it was.
func (p *peripheral) stop() {
	if p.advUp {
		if err := p.adapter.Call(ifaceLEAdv+".UnregisterAdvertisement", 0, advertPath).Err; err != nil {
			slog.Warn("unregister advertisement", "err", err)
		}
		p.advUp = false
	}
	if p.appUp {
		if err := p.adapter.Call(ifaceGatt+".UnregisterApplication", 0, appPath).Err; err != nil {
			slog.Warn("unregister GATT application", "err", err)
		}
		p.appUp = false
	}
	for _, o := range []struct {
		path  dbus.ObjectPath
		iface string
	}{{appPath, ifaceObjMgr}, {servicePath, ifaceService}, {charPath, ifaceChar}, {advertPath, ifaceAdvert}} {
		_ = p.conn.Export(nil, o.path, o.iface)
		_ = p.conn.Export(nil, o.path, "org.freedesktop.DBus.Properties")
		_ = p.conn.Export(nil, o.path, "org.freedesktop.DBus.Introspectable")
	}
	if !p.wasPowered {
		if err := p.adapter.Call("org.freedesktop.DBus.Properties.Set", 0, ifaceAdapter, "Powered", dbus.MakeVariant(false)).Err; err != nil {
			slog.Warn("restore adapter power", "err", err)
		}
	}
}

// watchBluez tells bluezGone when bluetoothd's bus name changes hands (a restart forgets our registrations).
func (p *peripheral) watchBluez() error {
	if err := p.conn.AddMatchSignal(
		dbus.WithMatchSender("org.freedesktop.DBus"),
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchOption("arg0", bluezName),
	); err != nil {
		return err
	}
	if err := p.conn.AddMatchSignal(
		dbus.WithMatchSender(bluezName),
		dbus.WithMatchInterface("org.freedesktop.DBus.Properties"),
		dbus.WithMatchMember("PropertiesChanged"),
		dbus.WithMatchOption("arg0", "org.bluez.Device1"),
	); err != nil {
		return err
	}
	signals := make(chan *dbus.Signal, 16)
	p.conn.Signal(signals)
	go func() {
		for s := range signals {
			switch {
			case s.Name == "org.freedesktop.DBus.NameOwnerChanged" && len(s.Body) >= 3:
				notify(p.bluezGone)
			case s.Name == "org.freedesktop.DBus.Properties.PropertiesChanged" && len(s.Body) >= 2:
				changed, _ := s.Body[1].(map[string]dbus.Variant)
				if c, ok := changed["Connected"]; ok {
					if connected, _ := c.Value().(bool); !connected {
						notify(p.disconnected)
					}
				}
			}
		}
	}()
	return nil
}

func notify(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// ---- exported D-Bus objects ----

type prop1 struct {
	name, sig string
	value     any
}

func exportProps(conn *dbus.Conn, path dbus.ObjectPath, iface string, methods any, props []prop1) error {
	m := map[string]*prop.Prop{}
	var intro []introspect.Property
	for _, p := range props {
		m[p.name] = &prop.Prop{Value: p.value, Emit: prop.EmitConst}
		intro = append(intro, introspect.Property{Name: p.name, Type: p.sig, Access: "read"})
	}
	if methods != nil {
		if err := conn.Export(methods, path, iface); err != nil {
			return err
		}
	}
	if _, err := prop.Export(conn, path, prop.Map{iface: m}); err != nil {
		return err
	}
	i := introspect.Interface{Name: iface, Properties: intro}
	if methods != nil {
		i.Methods = introspect.Methods(methods)
	}
	node := &introspect.Node{Interfaces: []introspect.Interface{i, prop.IntrospectData}}
	return conn.Export(introspect.NewIntrospectable(node), path, "org.freedesktop.DBus.Introspectable")
}

func (p *peripheral) export() error {
	om := &objectManager{}
	if err := p.conn.Export(om, appPath, ifaceObjMgr); err != nil {
		return err
	}
	node := &introspect.Node{Interfaces: []introspect.Interface{{Name: ifaceObjMgr, Methods: introspect.Methods(om)}}}
	if err := p.conn.Export(introspect.NewIntrospectable(node), appPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		return err
	}
	if err := exportProps(p.conn, servicePath, ifaceService, nil, []prop1{
		{"UUID", "s", serviceUUID},
		{"Primary", "b", true},
		{"Characteristics", "ao", []dbus.ObjectPath{charPath}},
	}); err != nil {
		return err
	}
	if err := exportProps(p.conn, charPath, ifaceChar, &characteristic{src: p.src, readDone: p.disconnected}, []prop1{
		{"UUID", "s", joinInfoUUID},
		{"Service", "o", servicePath},
		{"Flags", "as", []string{"read"}},
	}); err != nil {
		return err
	}
	return exportProps(p.conn, advertPath, ifaceAdvert, &advertisement{released: p.released}, []prop1{
		{"Type", "s", "peripheral"},
		{"ServiceUUIDs", "as", []string{serviceUUID}},
		{"LocalName", "s", p.name},
		{"Discoverable", "b", true},
	})
}

// objectManager tells BlueZ what the application offers.
type objectManager struct{}

func (objectManager) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	return map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		servicePath: {ifaceService: {
			"UUID":            dbus.MakeVariant(serviceUUID),
			"Primary":         dbus.MakeVariant(true),
			"Characteristics": dbus.MakeVariant([]dbus.ObjectPath{charPath}),
		}},
		charPath: {ifaceChar: {
			"UUID":    dbus.MakeVariant(joinInfoUUID),
			"Service": dbus.MakeVariant(servicePath),
			"Flags":   dbus.MakeVariant([]string{"read"}),
		}},
	}, nil
}

// characteristic answers each read with a fresh join record.
type characteristic struct {
	src *source
	// readDone is told after every read: the phone disconnects right after, and its connection may have ended our
	// advertising set (see peripheral.disconnected). BlueZ has no device object for these phones, so no signal says so.
	readDone chan struct{}
}

func (c *characteristic) ReadValue(options map[string]dbus.Variant) ([]byte, *dbus.Error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	value, err := c.src.record(ctx)
	if err != nil {
		slog.Warn("read refused", "err", err)
		return nil, dbus.NewError("org.bluez.Error.Failed", []any{err.Error()})
	}
	var offset uint16
	if o, ok := options["offset"]; ok {
		offset, _ = o.Value().(uint16)
	}
	if int(offset) > len(value) {
		return nil, dbus.NewError("org.bluez.Error.InvalidOffset", []any{"offset past the end"})
	}
	slog.Info("join record read", "bytes", len(value))
	notify(c.readDone)
	return value[offset:], nil
}

type advertisement struct{ released chan struct{} }

// Release is called by BlueZ when it drops the advertisement; the main loop registers it again.
func (a *advertisement) Release() *dbus.Error {
	select {
	case a.released <- struct{}{}:
	default:
	}
	return nil
}

// adapterPathFor accepts "hci0" or a full object path.
func adapterPathFor(adapter string) dbus.ObjectPath {
	return dbus.ObjectPath("/org/bluez/" + strings.TrimPrefix(adapter, "/org/bluez/"))
}
