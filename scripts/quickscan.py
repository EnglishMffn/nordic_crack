#!/usr/bin/env python3
"""
Phase 1: Scan for BLE devices and dump full GATT tree of the treadmill.

Usage:
  python3 scripts/quickscan.py              # scan and pick interactively
  python3 scripts/quickscan.py <MAC>        # skip scan, go straight to GATT dump
"""
import asyncio
import sys
from bleak import BleakScanner, BleakClient


async def scan():
    print("Scanning for BLE devices (10s) — make sure the iFit app is NOT connected...\n")
    devs = await BleakScanner.discover(timeout=10)
    devs.sort(key=lambda d: d.name or "")
    for i, d in enumerate(devs):
        uuids = d.metadata.get("uuids", []) if hasattr(d, "metadata") else []
        print(f"  [{i:2d}] {d.address}  {d.name or '(no name)':<30}  {uuids}")
    return devs


async def gatt_dump(addr: str):
    print(f"\nConnecting to {addr} ...")
    async with BleakClient(addr, timeout=20) as c:
        print(f"Connected. MTU={c.mtu_size}\n")
        for svc in c.services:
            print(f"SVC  {svc.uuid}  — {svc.description}")
            for ch in svc.characteristics:
                props = ", ".join(ch.properties)
                desc_val = ""
                if "read" in ch.properties:
                    try:
                        raw = await c.read_gatt_char(ch.uuid)
                        desc_val = f"  value={raw.hex(' ')}"
                    except Exception:
                        pass
                print(f"  CHR  {ch.uuid}  [{props}]{desc_val}")
                for d in ch.descriptors:
                    try:
                        dval = await c.read_gatt_descriptor(d.handle)
                        print(f"    DSC  {d.uuid}  handle={d.handle}  value={dval.hex(' ')}")
                    except Exception:
                        print(f"    DSC  {d.uuid}  handle={d.handle}")


async def main():
    if len(sys.argv) > 1:
        addr = sys.argv[1]
    else:
        devs = await scan()
        if not devs:
            print("No devices found.")
            return
        raw = input("\nEnter index or MAC of treadmill: ").strip()
        try:
            addr = devs[int(raw)].address
        except (ValueError, IndexError):
            addr = raw

    await gatt_dump(addr)


asyncio.run(main())
