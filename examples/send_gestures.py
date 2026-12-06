#!/usr/bin/env python3
"""Minimal example: feed HandTune from your own gesture system.

    pip install websockets
    python3 send_gestures.py

It sweeps a fake hand across the screen, then "pinches". Replace `fake_tracker`
with your real hand-tracking loop.
"""
import asyncio
import json
import math

import websockets


async def fake_tracker():
    t = 0.0
    while True:
        yield 0.5 + 0.3 * math.cos(t), 0.5 + 0.2 * math.sin(t * 1.3)
        t += 0.05
        await asyncio.sleep(1 / 30)


async def main():
    async with websockets.connect("ws://localhost:8080/ws") as ws:
        n = 0
        async for x, y in fake_tracker():
            await ws.send(json.dumps({"type": "cursor", "x": x, "y": y, "visible": True}))
            n += 1
            if n == 150:  # ~5 s in: pinch whatever the hand is over
                await ws.send(json.dumps({"type": "gesture", "name": "pinch"}))


asyncio.run(main())
