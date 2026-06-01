package ftms

import (
	"context"
	"encoding/binary"
	"log"
	"math"
	"github.com/EnglishMffn/nordic_crack/internal/state"
	"sync"
	"time"

	"tinygo.org/x/bluetooth"
)

var (
	ftmsSvcUUID   = bluetooth.New16BitUUID(0x1826)
	featureUUID   = bluetooth.New16BitUUID(0x2ACC)
	treadmillUUID = bluetooth.New16BitUUID(0x2ACD)
)

// Run registers the FTMS GATT service on adapter and advertises it as a
// connectable peripheral. hciID names the adapter (e.g. "hci0") and is used
// to address BlueZ over D-Bus. Notifies subscribers at ~1 Hz with metrics
// from store. Closes advReady once the advertisement is live (or on setup
// failure, so callers don't deadlock). Blocks until ctx is cancelled.
// adapter must already be enabled.
func Run(ctx context.Context, store *state.Store, adapter *bluetooth.Adapter, hciID string, advReady chan<- struct{}) {

	var once sync.Once
	signalReady := func() { once.Do(func() { close(advReady) }) }
	defer signalReady() // ensure callers never deadlock on a setup failure

	var featureChar bluetooth.Characteristic
	var treadmillChar bluetooth.Characteristic

	err := adapter.AddService(&bluetooth.Service{
		UUID: ftmsSvcUUID,
		Characteristics: []bluetooth.CharacteristicConfig{
			{
				Handle: &featureChar,
				UUID:   featureUUID,
				Value:  buildFeatureValue(),
				Flags:  bluetooth.CharacteristicReadPermission,
			},
			{
				Handle: &treadmillChar,
				UUID:   treadmillUUID,
				Flags:  bluetooth.CharacteristicNotifyPermission,
			},
		},
	})
	if err != nil {
		log.Printf("ftms: add service: %v", err)
		return
	}

	stopAdv, err := startAdvertisement("NordicFTMS", hciID)
	if err != nil {
		log.Printf("ftms: start advertisement: %v", err)
		return
	}
	defer stopAdv()
	signalReady()

	sub := store.Subscribe()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	var last state.Metrics
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-sub:
			last = m
		case <-ticker.C:
			pkt := buildTreadmillData(last)
			if _, err := treadmillChar.Write(pkt); err != nil {
				log.Printf("ftms: notify: %v", err)
			} else {
				log.Printf("ftms: speed=%.2f km/h  incline=%.2f%%  dist=%.1fm  elapsed=%v",
					last.SpeedKmh, last.InclinePct, last.DistanceM, last.Elapsed.Round(time.Second))
			}
		}
	}
}

// buildFeatureValue builds the 0x2ACC Fitness Machine Feature value.
// Two uint32 LE: [machine features][target setting features=0].
// Bits set: Total Distance (2), Inclination (3), Elapsed Time (12).
func buildFeatureValue() []byte {
	const features = uint32((1 << 2) | (1 << 3) | (1 << 12))
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b[0:], features)
	binary.LittleEndian.PutUint32(b[4:], 0)
	return b
}

// buildTreadmillData builds a 0x2ACD Treadmill Data packet per the FTMS spec:
//
//	[Flags u16][Speed u16, 0.01 km/h][TotalDist u24, 1m][Incline s16, 0.1%][Ramp s16, 0.1°][Elapsed u16, 1s]
//
// Speed: SpeedKmh×100 → 0.01 km/h units.
// Incline: InclinePct×10 → 0.1% units.
// Ramp angle: arctan(InclinePct/100) in degrees → 0.1° units (geometric belt angle).
func buildTreadmillData(m state.Metrics) []byte {
	const (
		flagTotalDist   = uint16(1 << 2)
		flagInclination = uint16(1 << 3)
		flagElapsed     = uint16(1 << 10)
	)
	flags := flagTotalDist | flagInclination | flagElapsed

	speedRaw := uint16(math.Round(m.SpeedKmh * 100))
	distRaw := uint32(math.Round(m.DistanceM))
	inclineRaw := int16(math.Round(m.InclinePct * 10))
	// Ramp angle is the geometric angle: arctan(incline/100), encoded at 0.1°.
	rampRaw := int16(math.Round(math.Atan(m.InclinePct/100.0) * (180.0 / math.Pi) * 10))
	elapsedSec := uint16(m.Elapsed.Truncate(time.Second).Seconds())

	pkt := make([]byte, 13)
	binary.LittleEndian.PutUint16(pkt[0:], flags)
	binary.LittleEndian.PutUint16(pkt[2:], speedRaw)
	pkt[4] = byte(distRaw)
	pkt[5] = byte(distRaw >> 8)
	pkt[6] = byte(distRaw >> 16)
	binary.LittleEndian.PutUint16(pkt[7:], uint16(inclineRaw))
	binary.LittleEndian.PutUint16(pkt[9:], uint16(rampRaw))
	binary.LittleEndian.PutUint16(pkt[11:], elapsedSec)
	return pkt
}
