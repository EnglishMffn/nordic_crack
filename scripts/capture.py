#!/usr/bin/env python3
"""
Phase 2: Capture live treadmill data, log to file (instrumented).

Protocol:
  Data service:  00001533-1412-efde-1523-785feabcd123
  Write:         00001534-1412-efde-1523-785feabcd123
  Notify:        00001535-1412-efde-1523-785feabcd123

Run:
  python3 scripts/capture.py --mac AA:BB:CC:DD:EE:FF [duration_seconds] [--ping keepalive|poll|none] [--no-init] [--device 0|1]

Defaults: duration 300s, --ping keepalive, init ON, device 0. --mac is required.
For metric capture use --ping poll (keepalive + 3-packet data poll each cycle).

Protocol confirmed against the working `neverlva` iFit web-BLE controller:
  1. Subscribe to notifications on 1535.
  2. Write the 4-packet "magic incantation" (init) once. Two device variants
     exist; ours (device 0) already elicited a response.
  3. Continuously alternate the two `fe021703` keepalive triples, ~1s apart,
     WRITE-WITH-RESPONSE. This resets the treadmill's ~20s kill-timer — it is
     NOT a metrics poll. The static 73-byte ACK it returns is expected.
  4. Real speed/incline metrics arrive as NOTIFICATIONS on 1535 once the belt
     moves. There is NO poll command; `fe021403` is a T6.5S command that
     crashes the T5 and must never be sent.
  * The 06e9 "auth code" is the SMP pairing passkey, already consumed by BlueZ
    bonding; it is never written to a GATT char.

Diagnostics: a disconnect callback logs the exact drop instant and stops all
loops; a watchdog logs seconds-since-connect. Press Enter to record a MARK,
which stamps the last data packet so you can tie console readings to bytes.
"""
import asyncio
import datetime
import sys
from pathlib import Path

from bleak import BleakClient

WRITE_UUID  = "00001534-1412-efde-1523-785feabcd123"
NOTIFY_UUID = "00001535-1412-efde-1523-785feabcd123"

AUTH_NOTIFY_A = "00001402-555e-e99c-e511-f9f4f8daeb24"
AUTH_NOTIFY_B = "00001404-555e-e99c-e511-f9f4f8daeb24"

LOG_PATH = Path(__file__).parent.parent / "docs" / "capture.log"

# "Magic incantation" init — two device variants (from neverlva pre_cmds).
# Same first packet, different auth blobs in packets 2-4. Device 0 is what
# already drew a response from our T5.
INIT_VARIANTS = [
    [
        bytes.fromhex("fe022c04"),
        bytes.fromhex("0012020402280428900701cec4b0aaa2a8949696"),
        bytes.fromhex("0112aca8a2bad0dccefe14003a52786486a6fc18"),
        bytes.fromhex("ff08324aa0880200004400000000000000000000"),
    ],
    [
        bytes.fromhex("fe022c04"),
        bytes.fromhex("00120204022805289004005978a5c0e9104d78a9"),
        bytes.fromhex("0112d8053079a0fd3879b8e52069d00d78a91845"),
        bytes.fromhex("ff08b01940800200003e00000000000000000000"),
    ],
]

# Data-request POLL — 3-packet write (taylorbowland 'Analyzing Reads').
# Sending only the fe021403 header (no continuations) is a truncated frame and
# is what crashed earlier runs. The full triple requests a TreadmillStateResponse
# (prefix 2e042e02) which arrives as notifications on 1535.
POLL = [
    bytes.fromhex("fe021403"),
    bytes.fromhex("001202040210041002000a1b9430000040500080"),
    bytes.fromhex("ff02182700000000000000000000000000000000"),
]

# Keepalive: alternate these two triples ~1s apart (neverlva cmd_ping).
# Device-independent. Resets the firmware kill-timer; returns a static ACK.
PING_VARIANTS = [
    [
        bytes.fromhex("fe021703"),
        bytes.fromhex("001202040213051302000d800a40000000000000"),
        bytes.fromhex("ff05000000847500000000000000000000000000"),
    ],
    [
        bytes.fromhex("fe021703"),
        bytes.fromhex("001202040213051302000d1b9431000040500080"),
        bytes.fromhex("ff05180000013000000000000000000000000000"),
    ],
]

logfile = None
last_data = None          # last 1535 packet seen (hex str)
connected = asyncio.Event()  # cleared when device disconnects


def log(msg: str):
    print(msg)
    if logfile:
        logfile.write(msg + "\n")
        logfile.flush()


def ts() -> str:
    return datetime.datetime.now().isoformat(timespec="milliseconds")


def try_decode(raw: bytes) -> str:
    """If a TreadmillStateResponse (tag 2e042e02) appears in the bytes, decode
    speed/incline. T5 layout: tag, one 0x02 sub-type byte, then fields —
    speed uint16 LE /100 km/h at tag+5, incline uint16 LE /100 % at tag+7.
    Validated against a known 1.0/3.0 mph + stepped-incline capture."""
    idx = raw.find(bytes.fromhex("2e042e02"))
    if idx < 0 or idx + 9 > len(raw):
        return ""
    speed_raw = int.from_bytes(raw[idx + 5:idx + 7], "little")
    incline_raw = int.from_bytes(raw[idx + 7:idx + 9], "little")
    return (f"  >>> DECODED  speed={speed_raw/100:.2f} km/h "
            f"({speed_raw/160.9:.2f} mph)  incline={incline_raw/100:.2f}%")


def on_notify(_, data: bytearray):
    global last_data
    last_data = data.hex(" ")
    log(f"{ts()}  1535  {last_data}")
    dec = try_decode(bytes(data))
    if dec:
        log(f"{ts()}{dec}")


def on_auth_notify(char, data: bytearray):
    suffix = char.uuid.split("-")[0][-4:]
    log(f"{ts()}  AUTH/{suffix}  {data.hex(' ')}")


def on_disconnect(_):
    log(f"{ts()}  *** DISCONNECTED by device ***")
    connected.clear()


async def write_cmd(c: BleakClient, packets: list[bytes], response: bool = True):
    # neverlva writes with-response and pauses 50ms before each 4-byte
    # (header) packet; mirror that exactly.
    for pkt in packets:
        if len(pkt) == 4:
            await asyncio.sleep(0.05)
        await c.write_gatt_char(WRITE_UUID, pkt, response=response)


async def prompt_loop():
    loop = asyncio.get_event_loop()
    n = 0
    while connected.is_set():
        await loop.run_in_executor(None, input, "")
        n += 1
        log(f"{ts()}  MARK  #{n}   last_data: {last_data}")


async def ping_loop(c: BleakClient, ping_mode: str):
    if ping_mode == "none":
        log(f"{ts()}  Ping mode = none (idle; testing whether silence alone drops the link).")
        return
    i = 0
    while connected.is_set():
        try:
            # Keepalive every cycle keeps the link past the ~20s kill-timer.
            await write_cmd(c, PING_VARIANTS[i % len(PING_VARIANTS)], response=True)
            # In poll mode, also request a state response (metrics) each cycle.
            if ping_mode == "poll":
                await write_cmd(c, POLL, response=True)
        except Exception as e:
            log(f"{ts()}  PING-ERR  {e}")
            return
        i += 1
        await asyncio.sleep(1.0)


async def read_loop(c: BleakClient):
    """Safely READ the 73-byte data value every 1s, log on change.

    On the T-series the live metrics live in the readable value of the data
    characteristic (taylorbowland 'Analyzing Reads'), not in notifications.
    A plain read is safe — only the fe021403 *write* crashes the link.
    """
    global last_data
    last_read = None
    while connected.is_set():
        try:
            val = bytes(await c.read_gatt_char(NOTIFY_UUID))
        except Exception as e:
            log(f"{ts()}  READ-ERR  {e}")
            return
        h = val.hex(" ")
        if h != last_read:
            log(f"{ts()}  1535(read)  {h}")
            dec = try_decode(val)
            if dec:
                log(f"{ts()}{dec}")
            last_read = h
            last_data = h
        await asyncio.sleep(1.0)


async def watchdog(start_iso: str):
    """Log seconds-since-connect periodically so the disconnect time is obvious."""
    t0 = datetime.datetime.now()
    while connected.is_set():
        await asyncio.sleep(5)
        if connected.is_set():
            secs = (datetime.datetime.now() - t0).total_seconds()
            log(f"{ts()}  ...alive {secs:.0f}s since connect")


async def main(mac: str, duration: int, ping_mode: str, do_init: bool, device: int):
    global logfile
    LOG_PATH.parent.mkdir(parents=True, exist_ok=True)
    logfile = open(LOG_PATH, "a")
    log(f"\n{'='*60}")
    log(f"{ts()}  SESSION START  mac={mac}  duration={duration}s  ping={ping_mode}  init={do_init}  device={device}")
    log(f"{'='*60}")

    log(f"{ts()}  Connecting to {mac} ...")
    async with BleakClient(mac, timeout=20, disconnected_callback=on_disconnect) as c:
        connected.set()
        log(f"{ts()}  Connected. Services: {sum(1 for _ in c.services)} found.")

        await c.start_notify(AUTH_NOTIFY_A, on_auth_notify)
        await c.start_notify(AUTH_NOTIFY_B, on_auth_notify)
        await c.start_notify(NOTIFY_UUID, on_notify)
        log(f"{ts()}  Subscribed to auth (1402/1404) and data (1535).")

        # NOTE: deliberately NOT writing 06e9 here — see module docstring.

        if do_init:
            log(f"{ts()}  Sending init (device {device} incantation) ...")
            await write_cmd(c, INIT_VARIANTS[device], response=True)
            await asyncio.sleep(1)
        else:
            log(f"{ts()}  Skipping init (--no-init): passive observation only.")

        log(f"{ts()}  Loops running for up to {duration}s (ping={ping_mode}).")
        log(f"  Start the belt now and press Enter on each speed/incline change.\n")

        start_iso = ts()
        try:
            await asyncio.wait_for(
                asyncio.gather(
                    ping_loop(c, ping_mode),
                    read_loop(c),
                    prompt_loop(),
                    watchdog(start_iso),
                ),
                timeout=duration,
            )
        except asyncio.TimeoutError:
            log(f"{ts()}  Duration elapsed.")
        except (asyncio.CancelledError, KeyboardInterrupt):
            pass

        if not connected.is_set():
            log(f"{ts()}  Loops stopped because the device disconnected.")

    log(f"{ts()}  Session ended.")
    logfile.close()


def parse_args(argv):
    mac = None
    duration = 300
    ping_mode = "keepalive"
    do_init = True
    device = 0
    i = 0
    while i < len(argv):
        a = argv[i]
        if a == "--mac":
            mac = argv[i + 1]
            i += 2
        elif a == "--ping":
            ping_mode = argv[i + 1]
            i += 2
        elif a == "--device":
            device = int(argv[i + 1])
            i += 2
        elif a == "--no-init":
            do_init = False
            i += 1
        elif a == "--init":
            do_init = True
            i += 1
        else:
            duration = int(a)
            i += 1
    if mac is None:
        sys.exit("--mac <MAC> is required (e.g. AA:BB:CC:DD:EE:FF)")
    if ping_mode not in ("keepalive", "poll", "none"):
        sys.exit("--ping must be 'keepalive', 'poll', or 'none'")
    if device not in (0, 1):
        sys.exit("--device must be 0 or 1")
    return mac, duration, ping_mode, do_init, device


if __name__ == "__main__":
    mac, duration, ping_mode, do_init, device = parse_args(sys.argv[1:])
    try:
        asyncio.run(main(mac, duration, ping_mode, do_init, device))
    except KeyboardInterrupt:
        print("\nStopped.")
