# nordic-crack

A Bluetooth bridge for the **NordicTrack T Series 5** treadmill (model NTL17624)
that translates the iFit BLE protocol into standard
**Bluetooth FTMS** (Fitness Machine Service, UUID 0x1826), allowing other apps to connect natively.

The bridge was built by reverse-engineering the iFit BLE protocol.
See [`docs/ifit-protocol.md`](docs/ifit-protocol.md) for the full protocol spec.

## How it works

```
NordicTrack T5  ──BLE──▶  ifit.Client  ──▶  state.Store  ──▶  ftms.Server  ──BLE──▶  any FTMS app
   (treadmill)             (central)                            (peripheral)
```

The bridge runs two goroutines on two separate BLE adapters:

- **Central** (`hci1` by default) — connects to the treadmill, sends the init +
  keepalive + poll sequence every ~1 s, and decodes speed / incline / distance from
  the `1535` notifications.
- **Peripheral** (`hci0` by default) — advertises FTMS service 0x1826, serves the
  Feature characteristic (0x2ACC) and notifies the Treadmill Data characteristic
  (0x2ACD) at 1 Hz.

## Hardware requirements

- **NordicTrack T Series 5** (NTL17624 / BMD-ICN-1 BT module). May work with other
  iFit treadmill models — the protocol is common across the T Series line, but byte
  offsets may differ.
- **Linux host** with two BLE adapters. Tested on:
  - Ubuntu 24.04 laptop (dev) + USB BLE dongle
  - Raspberry Pi Zero 2 W (production) + USB BLE dongle
  A single-radio setup will not work: the Realtek USB controller cannot advertise
  as peripheral while connected as central simultaneously.
- **BlueZ 5.72+**
- **Go 1.23+**

## Prerequisites

### 1. Bond the host to the treadmill (one-time)

The treadmill requires BLE bonding.

```bash
bluetoothctl
  scan on                          # find the treadmill (name "I_TL")
  pair   AA:BB:CC:DD:EE:FF         # use the treadmill's MAC
  # enter passkey when prompted
  trust  AA:BB:CC:DD:EE:FF
  quit
```

A solid blue light on the treadmill console indicates a successful bond.

### 2. Assign adapters

Decide which `hciN` index is the peripheral (phone-facing) and which is the
central (treadmill-facing). The central adapter must be the one bonded to the
treadmill in step 1.

```bash
hciconfig        # lists adapters and their addresses
```

### 3. Build

```bash
go build -o bridge .
```

Cross-compile for Raspberry Pi (arm64):

```bash
GOOS=linux GOARCH=arm64 go build -o bridge-pi .
```

## Usage

```bash
./bridge \
  --treadmill-mac  AA:BB:CC:DD:EE:FF \
  --peripheral-adapter hci0 \
  --central-adapter    hci1
```

| Flag | Default | Description |
|------|---------|-------------|
| `--treadmill-mac` | *(required)* | Bluetooth MAC of the treadmill |
| `--peripheral-adapter` | `hci0` | HCI adapter for FTMS peripheral (phone-facing) |
| `--central-adapter` | `hci1` | HCI adapter for iFit central (treadmill-facing) |

The bridge logs speed, incline, distance, and elapsed time once per second.
Press Ctrl-C or send SIGTERM for a clean shutdown.

### Verify with nRF Connect

Use the **nRF Connect** mobile app to confirm the bridge is advertising correctly:

- Service UUID `0x1826` should appear
- Read `0x2ACC` (Feature) — should return `0C 10 00 00 00 00 00 00`
- Subscribe to `0x2ACD` (Treadmill Data) — should receive notifications at 1 Hz
  with speed, distance, inclination, and elapsed time

### Connecting an app

Any app that supports the FTMS treadmill profile should work. The bridge
advertises as **NordicFTMS** — scan for it in your app's Bluetooth device list.

> **Note:** Apple Watch / Apple Health do not support FTMS. They use Apple GymKit
> (proprietary, certified hardware only) and will not see this bridge.

## Capture scripts (protocol analysis)

The `scripts/` directory contains Python tools used to reverse-engineer the protocol:

```bash
# Install dependencies
pip install bleak

# Scan for BLE devices and dump the GATT tree
python3 scripts/quickscan.py

# Capture live treadmill data with metrics decode
python3 scripts/capture.py --mac AA:BB:CC:DD:EE:FF --ping poll

# Decode an existing capture.log offline
python3 scripts/decode.py docs/capture.log
```

These scripts are development/debugging aids, not required for the bridge to run.

## Protocol

The full reverse-engineered protocol is documented in
[`docs/ifit-protocol.md`](docs/ifit-protocol.md), including:

- Connection flow and bonding requirements
- Init, keepalive, and poll byte sequences
- Packet framing (`fe`/`00`/`01`/`ff`)
- Field offsets and unit conversions for speed, incline, distance

## Deploy on Raspberry Pi (systemd)

```ini
# /etc/systemd/system/nordic-bridge.service
[Unit]
Description=NordicTrack FTMS Bridge
After=bluetooth.target

[Service]
ExecStart=/usr/local/bin/bridge \
  --treadmill-mac AA:BB:CC:DD:EE:FF \
  --peripheral-adapter hci0 \
  --central-adapter hci1
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
```

```bash
sudo cp bridge /usr/local/bin/bridge
sudo systemctl enable --now nordic-bridge
```

## Legal

This project was built by observing Bluetooth Low Energy traffic between a
NordicTrack treadmill and a phone — using hardware owned by the author.
No iFit or NordicTrack firmware, source code, cryptographic keys, or
copyrighted assets are included.

Reverse engineering for the purpose of achieving interoperability with
independently created software is explicitly permitted under 17 U.S.C.
§1201(f) (the DMCA interoperability exemption). This project's sole purpose
is interoperability: allowing the treadmill to communicate with third-party
fitness applications that support the open FTMS standard.

"NordicTrack" and "iFit" are trademarks of iFIT Health & Fitness, Inc.
This project is not affiliated with, endorsed by, or sponsored by iFIT.

## License

MIT — see [LICENSE](LICENSE).
