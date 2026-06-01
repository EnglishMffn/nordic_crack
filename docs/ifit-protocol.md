# iFit BLE Protocol — NordicTrack T Series 5 (NTL17624 / BMD-ICN-1)

> **Disclaimer:** This document is based entirely on black-box reverse engineering
> of BLE traffic captured from one specific hardware revision. It is not an official
> specification and carries no guarantee of accuracy or completeness. Byte offsets,
> scaling factors, and command sequences may differ on other firmware versions or
> iFit treadmill models. Use at your own risk.

---

## BLE Topology

| Role    | UUID                                       |
|---------|--------------------------------------------|
| Service | `00001533-1412-efde-1523-785feabcd123`     |
| Write   | `00001534-1412-efde-1523-785feabcd123`     |
| Notify  | `00001535-1412-efde-1523-785feabcd123`     |

Secondary service `00001400-555e-e99c-e511-f9f4f8daeb24` exists (chars `1401`–`1404`) but carries only status bytes (`03` = idle) — not live metrics. Purpose unknown.

---

## Connection flow (FINAL, confirmed working)

Prerequisite: the controller must be **bonded** to the treadmill once
(`bluetoothctl pair/trust`, passkey = console hex → decimal → 6 digits). Without
the bond the link drops in ~10 s; with it, encryption succeeds automatically.

1. Connect (use BlueZ cached services — forcing fresh GATT discovery disconnects).
2. Subscribe to notify on `1535` (also `1402`/`1404` optionally; status-only).
3. Send the 4-packet **init** (Device 0 variant) once. Writes go to `1534`,
   with-response, with a 50 ms pause before each 4-byte (header) packet.
4. Loop every ~1 s, with-response:
   a. one **keepalive** triple (alternate A/B each cycle) — resets the ~20 s
      firmware kill-timer (HCI reason 0x13 if you skip it);
   b. one **poll** triple — requests a `TreadmillStateResponse` on `1535`.
5. Reassemble the `1535` notification fragments and decode (see below).

Do **not** write the SMP passkey (`06 e9`) to any characteristic — it is consumed
by bonding; writing it is a no-op.

### Init sequence — write to `1534` (Device 0)
```
fe022c04
0012020402280428900701cec4b0aaa2a8949696
0112aca8a2bad0dccefe14003a52786486a6fc18
ff08324aa0880200004400000000000000000000
```

### Keepalive — alternate A/B each cycle, write to `1534`
```
# A
fe021703
001202040213051302000d800a40000000000000
ff05000000847500000000000000000000000000
# B
fe021703
001202040213051302000d1b9431000040500080
ff05180000013000000000000000000000000000
```

### Poll — write to `1534` each cycle (this is what produces metrics)
```
fe021403
001202040210041002000a1b9430000040500080
ff02182700000000000000000000000000000000
```
The lone header `fe021403` is a TRUNCATED frame and crashes the link — always
send all three packets. (Earlier "fe021403 crashes the T5" notes were wrong: the
crash was the missing keepalive / a truncated poll, not the poll opcode itself.)

---

## Packet framing

Notifications on `1535` arrive as 20-byte BLE ATT packets. Multi-packet messages are framed:

| First byte | Meaning       |
|------------|---------------|
| `fe`       | Start of message |
| `00`, `01` | Continuation  |
| `ff`       | End of message   |

The full GATT attribute value (73 bytes) appears as a combined read: the first 20 bytes are the current-state packet; bytes 20–72 appear static (device config/ID).

---

## Data packet format — CONFIRMED on the T Series 5 (2026-06-01)

The `F0 D3 10` community format does **not** apply to this device. Validated
against a live capture at known speeds (1.0/3.0 mph) and stepped incline.

### How metrics are obtained
Keepalive holds the link (the firmware kills any client ~20s after connect,
HCI reason 0x13, unless kept alive). To get metrics, send a 3-packet POLL each
cycle; the treadmill replies with a TreadmillStateResponse on 1535.

POLL (3 writes to 1534):
```
fe021403
001202040210041002000a1b9430000040500080
ff02182700000000000000000000000000000000
```

### Framing
Each state response arrives as 4 notification fragments on 1535:
```
fe 02 [SIZE] [COUNT]                      header (SIZE=0x32=50, COUNT=4)
00 [LEN] <payload>                        continuation 0
01 [LEN] <payload>                        continuation 1
ff [LEN] <payload>                        end
```
Reassemble by concatenating the continuation/end payloads (skip the 2-byte
`[seq][len]` of each). Full message = 50 bytes. The state-response tag
`2e 04 2e 02` sits at offset 3 of the reassembled payload, followed by a single
`02` sub-type byte, then the fields. (The whole header through incline fits
inside continuation-0, so live decode works without reassembly.)

### Fields (relative to the `2e 04 2e 02` tag; reassembled-offset in parens)
| Field    | tag+ | (abs) | Type       | Scale            | Confirmed |
|----------|------|-------|------------|------------------|-----------|
| sub-type | +4   | (7)   | u8 = 0x02  | —                | const     |
| Speed    | +5   | (8)   | uint16 LE  | /100 = km/h      | YES (=mph/160.9; FTMS-ready) |
| Incline  | +7   | (10)  | uint16 LE  | /100 = percent   | YES (clean 0.5% steps) |
| Incline2 | +9   | (12)  | uint16 LE  | /100 (duplicate) | YES |
| Distance | +11  | (14)  | uint16 LE  | **~1.03 m/unit** (cumulative odometer) | YES — rate scales 1:1 with speed |

NOTE: the +11 field was earlier mislabeled a "counter"/"time". The variable-speed
session (1.6→4.8 km/h) proved its rate scales 1:1 with speed → it is DISTANCE
(~1.03 m per unit, from speed integration). It is a cumulative odometer (does not
reset between runs); the `0` seen at a belt stop is just the idle frame. The
bridge subtracts the session-start value for per-workout distance.

Example continuation-0 (3.0 mph, 1.0%):
`00 12 01 04 02 2e 04 2e 02 02 e2 01 64 00 64 00 fd 00 00 00`
→ speed `e2 01`=0x01e2=482 → 4.82 km/h (3.00 mph); incline `64 00`=100 → 1.00%.

### off29 (32-bit LE, continuation-1 off 11) — likely CALORIES, not distance
Its rate fits `1158·speed_kmh + 2658/s`: a speed term PLUS a speed-independent
term. That base_rate·time + work·distance form = energy/calories. Tentative
(prior art never cracked calories). NOT distance, NOT pure time.

### Elapsed time — NOT transmitted as a clean field
No field has a flat, speed-independent rate. The constant `2c 01` = 300 in every
frame is the workout TARGET in seconds (5:00); the console counts DOWN from 5:00
by computing remaining time locally. The bridge should HOST-COMPUTE elapsed time
(it knows session start) — standard for FTMS. Not on the critical path.

### Optional: exact distance scale
Distance field (tag+11) is ~1.03 m/unit by speed integration. To pin the exact
constant: constant 3.0 mph for ~3 min, note console distance at two marks, divide
Δmeters by Δunits. Not required for a working bridge (1.03 m/unit is close enough).

### Decode tooling
- `scripts/capture.py --ping poll` logs `>>> DECODED speed/incline` live.
- `scripts/decode.py [log]` reassembles + decodes a whole capture offline.
