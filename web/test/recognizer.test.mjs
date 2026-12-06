// Run with: node --test web/test
import test from 'node:test';
import assert from 'node:assert/strict';
import { GestureRecognizer } from '../static/js/recognizer.js';

const W = 1280, H = 720;

/** 21 landmarks: wrist, middle MCP 100px apart; thumb/index tips `gap` px apart; index tip at (ix, iy). */
function hand({ ix = 640, iy = 360, gap = 120, palmX = 640, palmY = 500 } = {}) {
  const pts = Array.from({ length: 21 }, () => ({ x: palmX, y: palmY }));
  pts[0] = { x: palmX, y: palmY + 50 };   // wrist
  pts[9] = { x: palmX, y: palmY - 50 };   // middle MCP -> hand scale 100px
  pts[8] = { x: ix, y: iy };              // index tip
  pts[4] = { x: ix + gap, y: iy };        // thumb tip
  return pts;
}

test('no hand → not present, pinch cleared', () => {
  const r = new GestureRecognizer();
  r.update(hand({ gap: 10 }), W, H, 0);
  const s = r.update(null, W, H, 0.03);
  assert.equal(s.handPresent, false);
  assert.equal(s.isPinching, false);
});

test('cursor starts on the index tip and then eases toward it', () => {
  const r = new GestureRecognizer();
  let s = r.update(hand({ ix: 320, iy: 180 }), W, H, 0);
  assert.deepEqual(s.cursorNorm, [0.25, 0.25]);
  s = r.update(hand({ ix: 640, iy: 360 }), W, H, 0.03);
  // alpha 0.35: 320 + 0.35 * 320 = 432
  assert.ok(Math.abs(s.cursorNorm[0] * W - 432) < 1e-6);
});

test('pinch click fires once, with hysteresis', () => {
  const r = new GestureRecognizer();
  assert.equal(r.update(hand({ gap: 120 }), W, H, 0).isPinching, false);     // ratio 1.2
  let s = r.update(hand({ gap: 20 }), W, H, 0.03);                             // 0.2 < 0.32
  assert.equal(s.isPinching, true);
  assert.equal(s.pinchClicked, true);
  s = r.update(hand({ gap: 20 }), W, H, 0.06);
  assert.equal(s.pinchClicked, false);                                         // held, no second click
  s = r.update(hand({ gap: 38 }), W, H, 0.09);                                 // 0.38: between on/off
  assert.equal(s.isPinching, true);                                            // hysteresis keeps it
  s = r.update(hand({ gap: 50 }), W, H, 0.12);                                 // 0.5 > 0.42
  assert.equal(s.isPinching, false);
  s = r.update(hand({ gap: 20 }), W, H, 0.15);
  assert.equal(s.pinchClicked, true);                                          // new click
});

test('pinch ratio is scale invariant', () => {
  const a = new GestureRecognizer().update(hand({ gap: 30 }), W, H, 0);
  const small = hand({ gap: 15 });
  small[0] = { x: 640, y: 525 }; small[9] = { x: 640, y: 475 };               // half-size hand
  const b = new GestureRecognizer().update(small, W, H, 0);
  assert.ok(Math.abs(a.pinchRatio - b.pinchRatio) < 1e-9);
});

function sweep(r, fromX, toX, t0 = 0, steps = 6, dt = 0.03) {
  let last;
  for (let i = 0; i <= steps; i++) {
    const x = fromX + ((toX - fromX) * i) / steps;
    last = r.update(hand({ palmX: x, ix: x, gap: 120 }), W, H, t0 + i * dt);
    if (last.swipe) return last;
  }
  return last;
}

test('fast sideways palm motion = swipe in that direction', () => {
  assert.equal(sweep(new GestureRecognizer(), 300, 700).swipe, 'swipe_right');
  assert.equal(sweep(new GestureRecognizer(), 700, 300).swipe, 'swipe_left');
});

test('slow drift is not a swipe', () => {
  const r = new GestureRecognizer();
  assert.equal(sweep(r, 300, 700, 0, 40, 0.1).swipe, null);
});

test('vertical motion is not a swipe', () => {
  const r = new GestureRecognizer();
  let s;
  for (let i = 0; i <= 6; i++) s = r.update(hand({ palmY: 200 + i * 40 }), W, H, i * 0.03);
  assert.equal(s.swipe, null);
});

test('swipe cooldown suppresses an immediate second swipe', () => {
  const r = new GestureRecognizer();
  assert.equal(sweep(r, 300, 700, 0).swipe, 'swipe_right');
  assert.equal(sweep(r, 700, 300, 0.25).swipe, null);       // still cooling down
  assert.equal(sweep(r, 700, 300, 1.2).swipe, 'swipe_left'); // after 0.65 s
});

test('no swipe while pinching', () => {
  const r = new GestureRecognizer();
  let s;
  for (let i = 0; i <= 6; i++) s = r.update(hand({ palmX: 300 + i * 70, ix: 300 + i * 70, gap: 15 }), W, H, i * 0.03);
  assert.equal(s.isPinching, true);
  assert.equal(s.swipe, null);
});
