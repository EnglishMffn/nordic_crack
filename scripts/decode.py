#!/usr/bin/env python3
"""
Offline decoder/validator for captured iFit state frames.

Reads docs/capture.log, reassembles the fe/ff-framed fragments into full
50-byte TreadmillStateResponse messages, and decodes candidate fields.

T5 inner message (after the fe/ff framing is stripped) looks like:

  01 04 02 | 2e 04 2e 02 | 02 | SS SS | II II | II II | TT TT | ...
            ^state-resp tag        ^spd  ^incl  ^incl2  ^counter

Confirmed:
  speed   = uint16 LE at (tag + 5), units km/h*100  -> /100 km/h, /160.9 mph
  incline = uint16 LE at (tag + 7), units percent*100 -> /100 %
Tentative (located, scaling unconfirmed): a fast counter and a slow
distance-like accumulator further in; printed raw for analysis.

Usage: python3 scripts/decode.py [path/to/capture.log]
"""
import re
import sys
from pathlib import Path

TAG = bytes.fromhex("2e042e02")


def reassemble(fragments: list[bytes]):
    """Yield full payloads from a stream of fe/00/01.../ff fragments."""
    buf = bytearray()
    collecting = False
    for f in fragments:
        if not f:
            continue
        seq = f[0]
        if seq == 0xFE:            # header: [fe][len][size][count]
            buf = bytearray()
            collecting = True
            continue
        if not collecting:
            continue
        payload = f[2:2 + f[1]] if len(f) >= 2 else b""
        buf += payload
        if seq == 0xFF:            # end of message
            yield bytes(buf)
            collecting = False


def decode(msg: bytes):
    idx = msg.find(TAG)
    if idx < 0 or idx + 13 > len(msg):
        return None
    # extra 02 sub-type byte on the T5 sits at idx+4; fields follow.
    base = idx + 5
    spd = int.from_bytes(msg[base:base + 2], "little")
    inc = int.from_bytes(msg[base + 2:base + 4], "little")
    # DISTANCE: uint16 LE at offset 14 (tag+11). Confirmed via variable-speed
    # analysis: its rate scales 1:1 with speed -> distance. ~1.03 m per unit.
    dist = int.from_bytes(msg[14:16], "little")
    # off29 (32-bit LE) scales as base+speed -> likely CALORIES/energy, NOT
    # distance and NOT pure time. Tentative; kept for analysis.
    energy = int.from_bytes(msg[29:33], "little") if len(msg) >= 33 else 0
    return {
        "speed_kmh": spd / 100,
        "speed_mph": spd / 160.9,
        "incline_pct": inc / 100,
        "dist_raw": dist,
        "dist_m_prov": dist * 1.03,
        "energy_raw": energy,
        "raw": msg.hex(" "),
    }


def main(path: Path):
    line_re = re.compile(r"1535(?:\(read\))?\s+([0-9a-f ]+)$")
    frags = []
    for line in path.read_text().splitlines():
        m = line_re.search(line.strip())
        if not m:
            continue
        frags.append(bytes.fromhex(m.group(1).replace(" ", "")))

    seen = set()
    for msg in reassemble(frags):
        d = decode(msg)
        if not d:
            continue
        key = (round(d["speed_kmh"], 2), round(d["incline_pct"], 2), d["dist_raw"])
        if key in seen:
            continue
        seen.add(key)
        print(f"speed={d['speed_kmh']:5.2f} km/h ({d['speed_mph']:4.2f} mph)  "
              f"incline={d['incline_pct']:4.2f}%  "
              f"dist={d['dist_raw']:6d} (~{d['dist_m_prov']:6.1f} m)  "
              f"energy?={d['energy_raw']:9d}")


if __name__ == "__main__":
    p = Path(sys.argv[1]) if len(sys.argv) > 1 else Path(__file__).parent.parent / "docs" / "capture.log"
    main(p)
