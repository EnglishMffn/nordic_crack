package ifit

import (
	"bytes"
	"encoding/binary"
	"github.com/EnglishMffn/nordic_crack/internal/state"
	"time"
)

var tag = []byte{0x2e, 0x04, 0x2e, 0x02}

// maxSampleGap caps the dt used for distance integration. Polls arrive ~1 Hz;
// a larger gap means a missed/paused stretch or a clock jump, which we skip
// rather than integrate over with a stale speed.
const maxSampleGap = 5 * time.Second

// Decoder reassembles fe/00/01/ff-framed 1535 notification fragments and
// decodes the TreadmillStateResponse into Metrics.
type Decoder struct {
	buf        []byte
	collecting bool

	// Distance is host-integrated from speed (distM += speed·dt), not read from
	// the raw frame: the tag+11 field is unreliable — it mixes a speed term with
	// a constant/time term and overcounts roughly 2× at low speed. Speed is our
	// most-confirmed field, so ∫speed dt is the trustworthy distance, mirroring
	// how elapsed time is host-computed.
	distM    float64
	lastTime time.Time
	hasLast  bool

	now func() time.Time // injectable clock (tests override; defaults to time.Now)
}

func NewDecoder() *Decoder { return &Decoder{now: time.Now} }

// ResetSession clears per-session distance state (call on reconnect).
func (d *Decoder) ResetSession() {
	d.distM = 0
	d.hasLast = false
	d.lastTime = time.Time{}
}

// Feed accepts one notification fragment and returns (Metrics, true) when a
// complete reassembled message decodes successfully.
func (d *Decoder) Feed(frag []byte) (state.Metrics, bool) {
	if len(frag) == 0 {
		return state.Metrics{}, false
	}
	seq := frag[0]
	switch {
	case seq == 0xFE:
		d.buf = d.buf[:0]
		d.collecting = true
		return state.Metrics{}, false
	case !d.collecting:
		return state.Metrics{}, false
	default:
		if len(frag) >= 2 {
			plen := int(frag[1])
			payload := frag[2:]
			if plen < len(payload) {
				payload = payload[:plen]
			}
			d.buf = append(d.buf, payload...)
		}
		if seq == 0xFF {
			d.collecting = false
			return d.decode(d.buf)
		}
		return state.Metrics{}, false
	}
}

func (d *Decoder) decode(msg []byte) (state.Metrics, bool) {
	idx := bytes.Index(msg, tag)
	if idx < 0 || idx+13 > len(msg) {
		return state.Metrics{}, false
	}

	// sub-type byte at idx+4; speed/incline start at idx+5
	base := idx + 5
	if base+4 > len(msg) {
		return state.Metrics{}, false
	}
	speed := binary.LittleEndian.Uint16(msg[base : base+2])
	incline := binary.LittleEndian.Uint16(msg[base+2 : base+4])

	// Integrate distance from speed over wall-clock time between samples.
	// speed is km/h×100, so m/s = (speed/100)/3.6 = speed/360. A stopped belt
	// reports speed 0 and contributes nothing, so this naturally holds distance
	// flat across belt-stop idle frames without special-casing them.
	now := d.now()
	if d.hasLast {
		if dt := now.Sub(d.lastTime); dt > 0 && dt < maxSampleGap {
			d.distM += float64(speed) / 360.0 * dt.Seconds()
		}
	}
	d.lastTime = now
	d.hasLast = true

	return state.Metrics{
		SpeedKmh:   float64(speed) / 100,
		InclinePct: float64(incline) / 100,
		DistanceM:  d.distM,
		Updated:    now,
	}, true
}
