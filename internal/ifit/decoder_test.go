package ifit

import (
	"math"
	"github.com/EnglishMffn/nordic_crack/internal/state"
	"testing"
	"time"
)

// fragSeq wraps a payload into a minimal 3-fragment FE/cont0/FF sequence.
func fragSeq(payload []byte) [][]byte {
	split := 18
	if split > len(payload) {
		split = len(payload)
	}
	p0 := payload[:split]
	p1 := payload[split:]

	cont0 := make([]byte, 2+len(p0))
	cont0[0] = 0x00
	cont0[1] = byte(len(p0))
	copy(cont0[2:], p0)

	var endFrag []byte
	if len(p1) > 0 {
		endFrag = make([]byte, 2+len(p1))
		endFrag[0] = 0xFF
		endFrag[1] = byte(len(p1))
		copy(endFrag[2:], p1)
	} else {
		endFrag = []byte{0xFF, 0x00}
	}

	return [][]byte{
		{0xFE, 0x02, 0x32, 0x04}, // header
		cont0,
		endFrag,
	}
}

// buildPayload constructs a 32-byte reassembled payload with the 2e042e02 tag
// and the given speed (km/h×100), incline (%×100), and distRaw at the offsets
// confirmed by ifit-protocol.md.
func buildPayload(speed, incline, distRaw uint16) []byte {
	p := make([]byte, 32)
	// [01 04 02] prefix, tag at offset 3
	p[0], p[1], p[2] = 0x01, 0x04, 0x02
	p[3], p[4], p[5], p[6] = 0x2e, 0x04, 0x2e, 0x02
	p[7] = 0x02 // sub-type
	// speed at tag+5 = offset 8
	p[8] = byte(speed)
	p[9] = byte(speed >> 8)
	// incline at tag+7 = offset 10
	p[10] = byte(incline)
	p[11] = byte(incline >> 8)
	// incline2 (duplicate) at tag+9 = offset 12
	p[12] = byte(incline)
	p[13] = byte(incline >> 8)
	// dist at tag+11 = offset 14
	p[14] = byte(distRaw)
	p[15] = byte(distRaw >> 8)
	return p
}

func feedAll(d *Decoder, frags [][]byte) (state.Metrics, bool) {
	var last state.Metrics
	var got bool
	for _, f := range frags {
		if m, ok := d.Feed(f); ok {
			last = m
			got = true
		}
	}
	return last, got
}

func TestDecoder(t *testing.T) {
	tests := []struct {
		name        string
		speed       uint16 // km/h × 100
		incline     uint16 // % × 100
		distRaw     uint16
		wantKmh     float64
		wantIncline float64
	}{
		{
			name:        "protocol_doc_3mph_1pct",
			speed:       482, // 0x01e2 — 4.82 km/h (3.00 mph)
			incline:     100, // 0x0064 — 1.00%
			distRaw:     253,
			wantKmh:     4.82,
			wantIncline: 1.00,
		},
		{
			name:        "stopped",
			speed:       0,
			incline:     0,
			distRaw:     500,
			wantKmh:     0,
			wantIncline: 0,
		},
		{
			name:        "incline_5pct",
			speed:       161, // 1.61 km/h ≈ 1 mph
			incline:     500, // 5.00%
			distRaw:     800,
			wantKmh:     1.61,
			wantIncline: 5.00,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDecoder()
			m, ok := feedAll(d, fragSeq(buildPayload(tc.speed, tc.incline, tc.distRaw)))
			if !ok {
				t.Fatal("decoder returned no result")
			}
			if math.Abs(m.SpeedKmh-tc.wantKmh) > 0.005 {
				t.Errorf("speed %.3f km/h, want %.3f", m.SpeedKmh, tc.wantKmh)
			}
			if math.Abs(m.InclinePct-tc.wantIncline) > 0.005 {
				t.Errorf("incline %.3f%%, want %.3f", m.InclinePct, tc.wantIncline)
			}
		})
	}
}

func TestDecoderTruncated(t *testing.T) {
	d := NewDecoder()
	if _, ok := d.Feed([]byte{0xFE, 0x01, 0x00}); ok {
		t.Error("FE-only should not decode")
	}
	// continuation without prior FE — ignored
	if _, ok := d.Feed([]byte{0x00, 0x04, 0x01, 0x02, 0x03, 0x04}); ok {
		t.Error("orphan continuation should not decode")
	}
	// FF with no tag in accumulated buffer
	d.Feed([]byte{0xFE, 0x02, 0x32, 0x04})
	d.Feed([]byte{0x00, 0x04, 0xAA, 0xBB, 0xCC, 0xDD})
	if _, ok := d.Feed([]byte{0xFF, 0x00}); ok {
		t.Error("payload with no tag should not decode")
	}
}

func TestDecoderDistanceIntegration(t *testing.T) {
	d := NewDecoder()

	// Controllable clock so dt between samples is deterministic.
	base := time.Unix(1_000_000, 0)
	clk := base
	d.now = func() time.Time { return clk }

	// First frame at 4.82 km/h: no prior sample, so distance stays 0.
	m1, ok := feedAll(d, fragSeq(buildPayload(482, 0, 0)))
	if !ok {
		t.Fatal("expected decode on frame 1")
	}
	if m1.DistanceM != 0 {
		t.Errorf("first frame distM=%.3f, want 0", m1.DistanceM)
	}

	// 2 s later, still 4.82 km/h → 4.82/3.6 × 2 = 2.678 m.
	clk = base.Add(2 * time.Second)
	m2, ok := feedAll(d, fragSeq(buildPayload(482, 0, 0)))
	if !ok {
		t.Fatal("expected decode on frame 2")
	}
	want2 := 482.0 / 360.0 * 2.0
	if math.Abs(m2.DistanceM-want2) > 0.01 {
		t.Errorf("frame 2 distM=%.3f, want %.3f", m2.DistanceM, want2)
	}

	// 2 s later belt is stopped (speed 0) → distance must hold flat.
	clk = base.Add(4 * time.Second)
	mStop, ok := feedAll(d, fragSeq(buildPayload(0, 0, 0)))
	if !ok {
		t.Fatal("expected decode on belt-stop frame")
	}
	if math.Abs(mStop.DistanceM-want2) > 0.01 {
		t.Errorf("belt-stop distM=%.3f, want %.3f (held)", mStop.DistanceM, want2)
	}

	// Resume 2 s at 1.61 km/h → adds 1.61/3.6 × 2 = 0.894 m.
	clk = base.Add(6 * time.Second)
	m3, ok := feedAll(d, fragSeq(buildPayload(161, 0, 0)))
	if !ok {
		t.Fatal("expected decode on frame 3")
	}
	want3 := want2 + 161.0/360.0*2.0
	if math.Abs(m3.DistanceM-want3) > 0.01 {
		t.Errorf("frame 3 distM=%.3f, want %.3f", m3.DistanceM, want3)
	}

	// A gap longer than maxSampleGap is skipped (no stale-speed integration).
	clk = base.Add(6*time.Second + maxSampleGap + time.Second)
	m4, ok := feedAll(d, fragSeq(buildPayload(482, 0, 0)))
	if !ok {
		t.Fatal("expected decode on frame 4")
	}
	if math.Abs(m4.DistanceM-want3) > 0.01 {
		t.Errorf("after long gap distM=%.3f, want %.3f (unchanged)", m4.DistanceM, want3)
	}
}
