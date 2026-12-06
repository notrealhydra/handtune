// In-browser hand tracking with MediaPipe Tasks (Hand Landmarker), running on
// the same webcam stream that is shown as the backdrop. Frames never leave
// the page: no upload, no server round trip.
//
// The MediaPipe library and model are loaded on demand, first from
// /vendor/mediapipe/ (self-hosted, see scripts/vendor-mediapipe.sh) and
// otherwise from the public CDN.

import { CONFIG } from './config.js';
import { GestureRecognizer } from './recognizer.js';

const MP_VERSION = '0.10.14';
const SOURCES = [
  {
    name: 'local',
    lib: '/vendor/mediapipe/vision_bundle.mjs',
    wasm: '/vendor/mediapipe/wasm',
    model: '/vendor/mediapipe/hand_landmarker.task',
  },
  {
    name: 'cdn',
    lib: `https://cdn.jsdelivr.net/npm/@mediapipe/tasks-vision@${MP_VERSION}/vision_bundle.mjs`,
    wasm: `https://cdn.jsdelivr.net/npm/@mediapipe/tasks-vision@${MP_VERSION}/wasm`,
    model: 'https://storage.googleapis.com/mediapipe-models/hand_landmarker/hand_landmarker/float16/1/hand_landmarker.task',
  },
];

// Skeleton connections between the 21 landmarks.
const BONES = [
  [0, 1], [1, 2], [2, 3], [3, 4], [0, 5], [5, 6], [6, 7], [7, 8], [5, 9], [9, 10], [10, 11], [11, 12],
  [9, 13], [13, 14], [14, 15], [15, 16], [13, 17], [17, 18], [18, 19], [19, 20], [0, 17],
];

const FULL_INTERVAL = 1000 / 30; // ~30 detections/s while a hand is visible
const IDLE_INTERVAL = 1000 / 10; // ~10/s while looking for a hand, to save battery
const IDLE_AFTER_MS = 1500;

async function exists(url) {
  try {
    const r = await fetch(url, { method: 'HEAD', cache: 'no-store' });
    return r.ok;
  } catch { return false; }
}

export class HandTracker {
  /**
   * @param {object} o
   * @param {HTMLVideoElement} o.video  mirrored webcam element
   * @param {HTMLCanvasElement} [o.canvas] overlay for the hand skeleton
   * @param {(x:number,y:number,visible:boolean,pressed:boolean)=>void} o.onCursor
   * @param {(name:string)=>void} o.onGesture
   * @param {(state:string, detail?:string)=>void} o.onStatus  loading | ready | tracking | error
   */
  constructor(o) {
    Object.assign(this, o);
    this.recognizer = new GestureRecognizer();
    this.landmarker = null;
    this.running = false;
    this.handVisible = false;
    this.lastHandAt = 0;
    this.lastRun = 0;
    this.lastVideoTime = -1;
    this.ctx = o.canvas ? o.canvas.getContext('2d') : null;
  }

  async start() {
    if (this.running) return;
    this.running = true;
    this.onStatus('loading', 'Loading hand-tracking model…');
    try {
      this.landmarker = await this.createLandmarker();
    } catch (err) {
      console.error('[handtune] hand tracker failed to load:', err);
      this.running = false;
      this.onStatus('error', 'Hand tracking could not load (offline? see README: vendor MediaPipe)');
      return;
    }
    this.onStatus('ready');
    requestAnimationFrame((t) => this.loop(t));
  }

  stop() {
    this.running = false;
    this.clearOverlay();
    this.recognizer.reset();
    if (this.handVisible) { this.handVisible = false; this.onCursor(0, 0, false, false); }
    this.landmarker?.close?.();
    this.landmarker = null;
  }

  async createLandmarker() {
    let lastErr;
    const order = CONFIG.mediapipeBase ? [{
      name: 'custom',
      lib: `${CONFIG.mediapipeBase}/vision_bundle.mjs`,
      wasm: `${CONFIG.mediapipeBase}/wasm`,
      model: `${CONFIG.mediapipeBase}/hand_landmarker.task`,
    }] : SOURCES;
    for (const src of order) {
      try {
        if (src.name === 'local' && !(await exists(src.model))) continue; // not self-hosted
        const { FilesetResolver, HandLandmarker } = await import(/* @vite-ignore */ src.lib);
        const fileset = await FilesetResolver.forVisionTasks(src.wasm);
        const make = (delegate) => HandLandmarker.createFromOptions(fileset, {
          baseOptions: { modelAssetPath: src.model, delegate },
          runningMode: 'VIDEO',
          numHands: 1,
          minHandDetectionConfidence: 0.6,
          minHandPresenceConfidence: 0.6,
          minTrackingConfidence: 0.6,
        });
        try { return await make('GPU'); } catch (e) {
          console.info('[handtune] GPU delegate unavailable, using CPU:', e?.message || e);
          return await make('CPU');
        }
      } catch (err) {
        lastErr = err;
        console.info(`[handtune] MediaPipe source "${src.name}" failed:`, err?.message || err);
      }
    }
    throw lastErr || new Error('no MediaPipe source available');
  }

  loop(now) {
    if (!this.running) return;
    requestAnimationFrame((t) => this.loop(t));
    const v = this.video;
    if (document.hidden || !this.landmarker || v.readyState < 2 || !v.videoWidth) return;
    const interval = now - this.lastHandAt > IDLE_AFTER_MS ? IDLE_INTERVAL : FULL_INTERVAL;
    if (now - this.lastRun < interval || v.currentTime === this.lastVideoTime) return;
    this.lastRun = now;
    this.lastVideoTime = v.currentTime;

    let result;
    try {
      result = this.landmarker.detectForVideo(v, now);
    } catch (err) {
      console.warn('[handtune] detect failed:', err);
      return;
    }
    this.handle(result?.landmarks?.[0] || null, now);
  }

  handle(lms, now) {
    const vw = this.video.videoWidth, vh = this.video.videoHeight;
    if (!lms) {
      this.recognizer.update(null, vw, vh, now / 1000);
      if (this.handVisible) {
        this.handVisible = false;
        this.onCursor(0, 0, false, false);
        this.clearOverlay();
        this.onStatus('ready');
      }
      return;
    }
    // Mirror like the backdrop, and work in frame pixels (pinch ratio needs real distances).
    const pts = lms.map((p) => ({ x: (1 - p.x) * vw, y: p.y * vh }));
    const s = this.recognizer.update(pts, vw, vh, now / 1000);

    const [sx, sy] = this.toScreen(s.cursorNorm[0], s.cursorNorm[1]);
    this.onCursor(sx, sy, true, s.isPinching);
    if (s.swipe) this.onGesture(s.swipe);

    if (!this.handVisible) this.onStatus('tracking');
    this.handVisible = true;
    this.lastHandAt = now;
    this.drawSkeleton(pts, vw, vh, s.isPinching);
  }

  /** Map a point in the mirrored camera frame (0..1) to screen space (0..1), matching object-fit: cover. */
  toScreen(u, v, applyMargin = true) {
    const W = innerWidth, H = innerHeight;
    const vw = this.video.videoWidth, vh = this.video.videoHeight;
    const scale = Math.max(W / vw, H / vh);
    const dw = vw * scale, dh = vh * scale;
    let x = (u * dw + (W - dw) / 2) / W;
    let y = (v * dh + (H - dh) / 2) / H;
    const m = applyMargin ? CONFIG.trackMargin : 0;
    if (m > 0) { // let the hand reach the screen edges without leaving the camera frame
      x = (x - 0.5) / (1 - 2 * m) + 0.5;
      y = (y - 0.5) / (1 - 2 * m) + 0.5;
    }
    return [Math.min(1, Math.max(0, x)), Math.min(1, Math.max(0, y))];
  }

  clearOverlay() {
    if (this.ctx) this.ctx.clearRect(0, 0, this.canvas.width, this.canvas.height);
  }

  drawSkeleton(pts, vw, vh, pinching) {
    if (!this.ctx || !CONFIG.skeleton) return;
    const c = this.canvas;
    if (c.width !== innerWidth || c.height !== innerHeight) { c.width = innerWidth; c.height = innerHeight; }
    const g = this.ctx;
    g.clearRect(0, 0, c.width, c.height);
    const P = pts.map((p) => {
      const [x, y] = this.toScreen(p.x / vw, p.y / vh, false);
      return [x * c.width, y * c.height];
    });
    g.lineWidth = 2;
    g.lineCap = 'round';
    g.strokeStyle = pinching ? 'rgba(30,215,96,.85)' : 'rgba(255,255,255,.55)';
    g.beginPath();
    for (const [a, b] of BONES) { g.moveTo(P[a][0], P[a][1]); g.lineTo(P[b][0], P[b][1]); }
    g.stroke();
    g.fillStyle = pinching ? '#1ed760' : '#fff';
    for (const [x, y] of P) { g.beginPath(); g.arc(x, y, 3, 0, Math.PI * 2); g.fill(); }
  }
}
