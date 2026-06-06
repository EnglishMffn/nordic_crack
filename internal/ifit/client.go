package ifit

import (
	"context"
	"encoding/hex"
	"fmt"
	"log"
	"github.com/EnglishMffn/nordic_crack/internal/state"
	"strings"
	"time"

	"tinygo.org/x/bluetooth"
)

// Full 128-bit UUIDs for the iFit service on the NordicTrack T Series 5.
const (
	svcUUIDStr    = "00001533-1412-efde-1523-785feabcd123"
	writeUUIDStr  = "00001534-1412-efde-1523-785feabcd123"
	notifyUUIDStr = "00001535-1412-efde-1523-785feabcd123"
)

// Command sequences — write to 1534 with-response, 50 ms pause before each packet.
var (
	initSeq = mustHexFrames(
		"fe022c04",
		"0012020402280428900701cec4b0aaa2a8949696",
		"0112aca8a2bad0dccefe14003a52786486a6fc18",
		"ff08324aa0880200004400000000000000000000",
	)
	keepaliveA = mustHexFrames(
		"fe021703",
		"001202040213051302000d800a40000000000000",
		"ff05000000847500000000000000000000000000",
	)
	keepaliveB = mustHexFrames(
		"fe021703",
		"001202040213051302000d1b9431000040500080",
		"ff05180000013000000000000000000000000000",
	)
	pollCmd = mustHexFrames(
		"fe021403",
		"001202040210041002000a1b9430000040500080",
		"ff02182700000000000000000000000000000000",
	)
)

func mustHexFrames(hexStrs ...string) [][]byte {
	out := make([][]byte, len(hexStrs))
	for i, s := range hexStrs {
		b, err := hex.DecodeString(s)
		if err != nil {
			panic("bad hex literal: " + s)
		}
		out[i] = b
	}
	return out
}

// Run connects to the treadmill at mac and streams decoded metrics into store.
// It reconnects with exponential backoff on disconnect until ctx is cancelled.
// adapter must already be enabled.
func Run(ctx context.Context, store *state.Store, adapter *bluetooth.Adapter, mac string) {
	dec := NewDecoder()
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		if err := runOnce(ctx, store, dec, adapter, mac); err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("ifit: %v; reconnecting in %v", err, backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
		} else {
			backoff = time.Second
		}
	}
}

// runOnce requires adapter.Enable() to have been called before Run.
func runOnce(ctx context.Context, store *state.Store, dec *Decoder, adapter *bluetooth.Adapter, mac string) error {
	addr, err := scanForDevice(ctx, adapter, mac)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}

	log.Printf("ifit: connecting to %s", mac)
	device, err := adapter.Connect(addr, bluetooth.ConnectionParams{})
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer device.Disconnect()
	log.Printf("ifit: connected")
	time.Sleep(500 * time.Millisecond)

	allSvcs, err := device.DiscoverServices(nil)
	if err != nil {
		return fmt.Errorf("discover services: %w", err)
	}
	log.Printf("ifit: found %d services:", len(allSvcs))
	for _, s := range allSvcs {
		log.Printf("ifit:   svc %s", s.UUID().String())
	}

	svcUUID, _ := bluetooth.ParseUUID(svcUUIDStr)
	var svcs []bluetooth.DeviceService
	for _, s := range allSvcs {
		if s.UUID() == svcUUID {
			svcs = append(svcs, s)
		}
	}
	if len(svcs) == 0 {
		return fmt.Errorf("service %s not found among %d services", svcUUIDStr, len(allSvcs))
	}

	writeUUID, _ := bluetooth.ParseUUID(writeUUIDStr)
	notifyUUID, _ := bluetooth.ParseUUID(notifyUUIDStr)
	chars, err := svcs[0].DiscoverCharacteristics([]bluetooth.UUID{writeUUID, notifyUUID})
	if err != nil {
		return fmt.Errorf("discover characteristics: %w", err)
	}

	var writeChar, notifyChar bluetooth.DeviceCharacteristic
	var foundWrite, foundNotify bool
	for _, c := range chars {
		u := c.UUID()
		switch {
		case u == writeUUID:
			writeChar = c
			foundWrite = true
		case u == notifyUUID:
			notifyChar = c
			foundNotify = true
		}
	}
	if !foundWrite || !foundNotify {
		return fmt.Errorf("could not find write/notify characteristics")
	}

	rawFrames := make(chan []byte, 64)
	if err := notifyChar.EnableNotifications(func(buf []byte) {
		cp := make([]byte, len(buf))
		copy(cp, buf)
		select {
		case rawFrames <- cp:
		default:
			log.Printf("ifit: raw frame channel full, dropping fragment")
		}
	}); err != nil {
		return fmt.Errorf("enable notifications: %w", err)
	}

	if err := writeFrames(writeChar, initSeq); err != nil {
		return fmt.Errorf("init: %w", err)
	}
	log.Printf("ifit: init sent; keepalive+poll loop running")

	dec.ResetSession()
	sessionStart := time.Now()

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	kaToggle := false

	for {
		select {
		case <-ctx.Done():
			return nil
		case raw := <-rawFrames:
			if m, ok := dec.Feed(raw); ok {
				m.Elapsed = time.Since(sessionStart)
				store.Set(m)
			}
		case <-tick.C:
			ka := keepaliveA
			if kaToggle {
				ka = keepaliveB
			}
			kaToggle = !kaToggle
			if err := writeFrames(writeChar, ka); err != nil {
				return fmt.Errorf("keepalive write: %w", err)
			}
			if err := writeFrames(writeChar, pollCmd); err != nil {
				return fmt.Errorf("poll write: %w", err)
			}
		}
	}
}

// scanForDevice runs a BLE scan until the treadmill is found or ctx is cancelled.
func scanForDevice(ctx context.Context, adapter *bluetooth.Adapter, mac string) (bluetooth.Address, error) {
	log.Printf("ifit: scanning for %s", mac)
	addrCh := make(chan bluetooth.Address, 1)
	errCh := make(chan error, 1)

	go func() {
		errCh <- adapter.Scan(func(adapter *bluetooth.Adapter, result bluetooth.ScanResult) {
			if strings.EqualFold(result.Address.String(), mac) {
				select {
				case addrCh <- result.Address:
				default:
				}
				adapter.StopScan()
			}
		})
	}()

	select {
	case addr := <-addrCh:
		<-errCh // drain the scan goroutine
		return addr, nil
	case err := <-errCh:
		if err != nil {
			return bluetooth.Address{}, fmt.Errorf("scan: %w", err)
		}
		return bluetooth.Address{}, fmt.Errorf("scan ended without finding %s", mac)
	case <-ctx.Done():
		adapter.StopScan()
		<-errCh
		return bluetooth.Address{}, ctx.Err()
	}
}

// writeFrames sends each frame to the characteristic with-response, with the
// 50 ms inter-packet pause required by the firmware.
func writeFrames(char bluetooth.DeviceCharacteristic, frames [][]byte) error {
	for _, f := range frames {
		time.Sleep(50 * time.Millisecond)
		if _, err := char.Write(f); err != nil {
			return err
		}
	}
	return nil
}
