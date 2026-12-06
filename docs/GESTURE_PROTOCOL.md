# Gesture protocol

HandTune does **not** do hand tracking. Your own gesture system does that and
tells HandTune what the hand is doing. There are three ways to connect it; pick
whichever fits your stack.

Coordinates are **normalised screen space**: `x` and `y` run from `0` to `1`,
`(0,0)` is the top-left of the screen *as the user sees it*. If your tracker
reports raw (un-mirrored) camera coordinates, either flip `x` yourself or open
the UI with `?mirror=1`.

## 1. WebSocket (recommended)

Connect to `ws://localhost:8080/ws` and send JSON text messages.

| Message | Fields | Meaning |
|---|---|---|
| cursor | `{"type":"cursor","x":0.42,"y":0.55,"visible":true,"pressed":false}` | Where the hand is. Send at your tracking rate (30-60 Hz is fine). `visible:false` when the hand leaves the frame. A `pressed` change from false to true counts as a select (a held pinch). |
| gesture | `{"type":"gesture","name":"pinch"}` | A discrete gesture. May also carry `x`,`y` and `value`. |

Gesture names are mapped to actions in
[`web/static/js/config.js`](../web/static/js/config.js) (`gestureMap`), so use
your own names and add them there. Defaults:

| Action | Default gesture names |
|---|---|
| select (pick album / play-pause in player / seek on the bar) | `select`, `pinch`, `pinch_start`, `click`, `tap`, `grab` |
| back to grid | `back`, `open_palm`, `palm`, `cancel`, `release` |
| next / previous (track in player, page in grid) | `swipe_right` / `swipe_left`, `next` / `prev` |
| page up / down | `swipe_up`, `swipe_down` |
| play / pause | `fist`, `playpause` |
| volume | `thumbs_up`, `thumbs_down`, or `{"name":"volume","value":0.6}` |
| seek | `seek_forward`, `seek_back` |

`swipe_right` means the hand moved toward the **right of the screen** (= next), matching `vision/gesture_recognizer.py`.

Hand tracking is built into the page; this protocol is for external trackers (like the Python bridge).

The server replies with `hello`, then `state` messages whenever playback
changes. You can ignore them, or use them to show feedback in your own app.

Playback can also be driven directly (no UI needed to decide anything):

```json
{"type":"cmd","action":"play","id":"demo-03"}
{"type":"cmd","action":"toggle"}        // pause, resume, next, prev
{"type":"cmd","action":"seek","position":42}
{"type":"cmd","action":"volume","volume":0.5}   // or "delta": -0.1
```

## 2. HTTP POST

For shell scripts and tools without WebSocket support:

```sh
curl -X POST localhost:8080/api/gesture -H 'Content-Type: application/json' \
     -d '{"type":"cursor","x":0.5,"y":0.5}'
curl -X POST localhost:8080/api/gesture -H 'Content-Type: application/json' \
     -d '{"type":"gesture","name":"pinch"}'
```

## 3. In the page (browser-based trackers, e.g. MediaPipe JS)

```js
HandTune.cursor(x, y, visible, pressed);   // every frame
HandTune.gesture('swipe_left');
// or: dispatchEvent(new CustomEvent('handtune:gesture', {detail:{name:'pinch'}}))
```

## Python example

See [`examples/send_gestures.py`](../examples/send_gestures.py).

## Tuning

URL parameters: `?mirror=1` flip X, `?smooth=30` snappier cursor, `?dwell=1500`
auto-select after resting 1.5 s on an album (for gesture sets without a pinch),
`?camera=0` no webcam backdrop, `?audio=0` silent screen, `?tiles=48` albums per page.
