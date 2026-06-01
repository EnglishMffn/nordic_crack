package ftms

import (
	"fmt"
	"log"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	bluezDest  = "org.bluez"
	advPath    = dbus.ObjectPath("/org/nordicbridge/ftmsadv")
	ftmsSvcStr = "00001826-0000-1000-8000-00805f9b34fb"
)

// advObj provides the Release() method BlueZ calls when the advertisement is removed.
type advObj struct{}

func (advObj) Release() *dbus.Error { return nil }

// startAdvertisement registers a connectable ("peripheral") BLE advertisement
// for the FTMS service on the adapter identified by hciID (e.g. "hci0").
//
// We use D-Bus directly so we can specify type "peripheral" — tinygo/bluetooth's
// advertisement API hardcodes type "broadcast" (non-connectable) in gap_linux.go.
//
// Returns a cleanup func that unregisters the advertisement on shutdown.
func startAdvertisement(localName, hciID string) (func(), error) {
	bus, err := dbus.SystemBus()
	if err != nil {
		return nil, fmt.Errorf("system bus: %w", err)
	}

	adapterPath := dbus.ObjectPath("/org/bluez/" + hciID)

	// FTMS Service Data (spec §3.1.1): byte 0 = Flags (bit0 = Fitness Machine
	// Available), bytes 1-2 = Machine Type uint16 LE (bit0 = Treadmill).
	ftmsServiceData := []byte{0x01, 0x01, 0x00}

	_, err = prop.Export(bus, advPath, map[string]map[string]*prop.Prop{
		"org.bluez.LEAdvertisement1": {
			"Type":         {Value: "peripheral"},
			"ServiceUUIDs": {Value: []string{ftmsSvcStr}},
			"ServiceData": {Value: map[string]dbus.Variant{
				ftmsSvcStr: dbus.MakeVariant(ftmsServiceData),
			}},
			"LocalName": {Value: localName},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("export adv props: %w", err)
	}

	if err := bus.Export(advObj{}, advPath, "org.bluez.LEAdvertisement1"); err != nil {
		return nil, fmt.Errorf("export adv iface: %w", err)
	}

	hci := bus.Object(bluezDest, adapterPath)

	const maxRetries = 20
	var regErr error
	for i := 0; i < maxRetries; i++ {
		if i > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		call := hci.Call("org.bluez.LEAdvertisingManager1.RegisterAdvertisement", 0,
			advPath, map[string]dbus.Variant{})
		if call.Err == nil {
			break
		}
		regErr = call.Err
		log.Printf("ftms: RegisterAdvertisement attempt %d/%d: %v", i+1, maxRetries, call.Err)
		if i == maxRetries-1 {
			return nil, fmt.Errorf("RegisterAdvertisement: %w", regErr)
		}
	}

	// Keep advertising indefinitely (default is 180 s).
	hci.Call("org.freedesktop.DBus.Properties.Set", 0,
		"org.bluez.Adapter1", "DiscoverableTimeout", dbus.MakeVariant(uint32(0)))
	if call := hci.Call("org.freedesktop.DBus.Properties.Set", 0,
		"org.bluez.Adapter1", "Discoverable", dbus.MakeVariant(true)); call.Err != nil {
		log.Printf("ftms: set discoverable: %v (non-fatal)", call.Err)
	}

	log.Printf("ftms: advertising %q as connectable peripheral on %s (FTMS 0x1826)", localName, hciID)

	return func() {
		hci.Call("org.bluez.LEAdvertisingManager1.UnregisterAdvertisement", 0, advPath)
	}, nil
}
