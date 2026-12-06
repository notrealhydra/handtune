// Turns raw hand landmarks into a smoothed cursor, a pinch "click" and
// horizontal swipes. This is a line-for-line port of vision/gesture_recognizer.py
// (same thresholds, same hysteresis), so behaviour matches the Python version.
//
// Input points are in *pixel space of the mirrored camera frame*, because the
// pinch ratio is a ratio of pixel distances and must see the real aspect ratio.

export const DEFAULTS = {
  smoothingAlpha: 0.35,
  pinchOn: 0.32,   // pinch starts below this thumb-index / palm-size ratio
  pinchOff: 0.42,  // and ends above this (hysteresis stops flicker)
  swipeWindowSec: 0.25,
  swipeMinDist: 0.22, // fraction of frame width travelled inside the window
  swipeCooldownSec: 0.65,
};

// MediaPipe landmark indices
const WRIST = 0, THUMB_TIP = 4, INDEX_TIP = 8, MIDDLE_MCP = 9;

const dist = (a, b) => Math.hypot(b.x - a.x, b.y - a.y);

export class GestureRecognizer {
  constructor(opts = {}) {
    Object.assign(this, DEFAULTS, opts);
    this.reset();
  }

  reset() {
    this.sx = null;
    this.sy = null;
    this.isPinching = false;
    this.palmHistory = []; // [t, x, y] with x,y normalised 0..1
    this.lastSwipe = -Infinity;
  }

  /**
   * @param {Array<{x:number,y:number}>|null} pts 21 landmarks in mirrored pixel space, or null if no hand
   * @param {number} w frame width in px
   * @param {number} h frame height in px
   * @param {number} nowSec monotonic time in seconds
   */
  update(pts, w, h, nowSec) {
    if (!pts) {
      this.isPinching = false;
      this.palmHistory.length = 0;
      return { handPresent: false, cursorNorm: null, pinchRatio: null, isPinching: false, pinchClicked: false, swipe: null };
    }
    const wrist = pts[WRIST], thumb = pts[THUMB_TIP], index = pts[INDEX_TIP], mid = pts[MIDDLE_MCP];

    // 1. Smoothed cursor on the index fingertip
    if (this.sx === null) { this.sx = index.x; this.sy = index.y; }
    else {
      this.sx = this.smoothingAlpha * index.x + (1 - this.smoothingAlpha) * this.sx;
      this.sy = this.smoothingAlpha * index.y + (1 - this.smoothingAlpha) * this.sy;
    }
    const cursorNorm = [this.sx / w, this.sy / h];

    // 2. Scale-invariant pinch with hysteresis
    const handScale = Math.max(dist(wrist, mid), 1);
    const pinchRatio = dist(thumb, index) / handScale;
    const was = this.isPinching;
    if (!this.isPinching && pinchRatio < this.pinchOn) this.isPinching = true;
    else if (this.isPinching && pinchRatio > this.pinchOff) this.isPinching = false;
    const pinchClicked = !was && this.isPinching;

    // 3. Swipe: palm centre travelling sideways inside a short window
    const px = ((wrist.x + mid.x) * 0.5) / w;
    const py = ((wrist.y + mid.y) * 0.5) / h;
    this.palmHistory.push([nowSec, px, py]);
    while (this.palmHistory.length && nowSec - this.palmHistory[0][0] > this.swipeWindowSec) this.palmHistory.shift();

    let swipe = null;
    if (nowSec - this.lastSwipe >= this.swipeCooldownSec && !this.isPinching && this.palmHistory.length >= 3) {
      const [, ox, oy] = this.palmHistory[0];
      const dx = px - ox, dy = py - oy;
      if (Math.abs(dx) >= this.swipeMinDist && Math.abs(dx) > Math.abs(dy) * 1.5) {
        swipe = dx > 0 ? 'swipe_right' : 'swipe_left';
        this.lastSwipe = nowSec;
        this.palmHistory.length = 0;
      }
    }
    return { handPresent: true, cursorNorm, pinchRatio, isPinching: this.isPinching, pinchClicked, swipe };
  }
}
