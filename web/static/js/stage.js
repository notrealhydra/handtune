// The album stage: a grid of covers that swell toward your hand, and a
// "focus" layout that flies the chosen cover to the centre.
//
// Every tile has a handful of springs (position, size, opacity, shading). Each
// frame we compute where each tile *wants* to be for the current mode and let
// the springs chase it, so every transition (intro, hover, select, swipe,
// back) is physically smooth and interruptible.

import { CONFIG } from './config.js';

const clamp = (v, a, b) => Math.min(b, Math.max(a, v));
const smoothstep = (t) => t * t * (3 - 2 * t);
const damping = (k, ratio = 1) => 2 * Math.sqrt(k) * ratio;

class Spring {
  constructor(v = 0) { this.v = v; this.t = v; this.vel = 0; }
  snap(v) { this.v = this.t = v; this.vel = 0; }
  step(dt, k, c) {
    const a = k * (this.t - this.v) - c * this.vel;
    this.vel += a * dt;
    this.v += this.vel * dt;
  }
}

// Spring presets: [stiffness, damping ratio]. Ratio < 1 gives a touch of overshoot.
const GRID = { pos: [230, 1], size: [260, 0.9], fade: [220, 1.1] };
const FOCUS = { pos: [150, 0.82], size: [160, 0.8], fade: [200, 1.1] };

export class Stage {
  constructor(root) {
    this.root = root;
    this.all = [];
    this.tiles = [];
    this.page = 0;
    this.pages = 1;
    this.mode = 'grid'; // 'grid' | 'focus'
    this.focusIdx = -1;
    this.cursor = { x: 0, y: 0, visible: false };
    this.hoverIdx = -1;
    this.playingId = null;
    this.playing = false;
    this.introStart = null; // null until begin() (the start screen is still up)
    this.introEnd = Infinity;
    this.introHold = CONFIG.introHoldMs;
    this.W = innerWidth;
    this.H = innerHeight;
    this.pitch = 100;
    this.BASE = 400;
    addEventListener('resize', () => this.layout(false));
  }

  // ------------------------------------------------------------- building

  setTracks(tracks) {
    this.all = tracks;
    this.pages = Math.max(1, Math.ceil(tracks.length / CONFIG.maxTiles));
    this.buildPage(0);
  }

  buildPage(page) {
    this.root.replaceChildren();
    this.tiles = [];
    const per = CONFIG.maxTiles;
    const slice = this.all.slice(page * per, page * per + per);
    slice.forEach((track, i) => this.tiles.push(this.makeTile(track, i)));
    this.page = page;
    this.hoverIdx = -1;
    this.layout(true);
    if (this.introStart !== null) this.scheduleIntro(performance.now(), page === 0 ? this.introHold : 450);
  }

  makeTile(track, i) {
    const el = document.createElement('div');
    el.className = 'tile';
    const img = new Image();
    img.alt = '';
    img.decoding = 'async';
    img.draggable = false;
    img.onerror = () => el.classList.add('noimg');
    img.src = `${track.coverUrl}?size=${CONFIG.coverSize}`;
    const shade = document.createElement('div');
    shade.className = 'shade';
    const edge = document.createElement('div');
    edge.className = 'edge';
    const ring = document.createElement('div');
    ring.className = 'ring';
    el.append(img, shade, edge, ring);
    this.root.append(el);
    return {
      el, shade, edge, ring, track, i,
      x: new Spring(), y: new Spring(), s: new Spring(), o: new Spring(), d: new Spring(), e: new Spring(), r: new Spring(),
      gx: 0, gy: 0, col: 0, row: 0, showAt: 0, collapseAt: 0,
      hot: false, hotApplied: false, vis: true, z: -1,
    };
  }

  /** Recompute grid geometry. When `snap` is true the springs jump to their first position. */
  layout(snap) {
    const W = (this.W = innerWidth);
    const H = (this.H = innerHeight);
    const m = Math.max(1, this.tiles.length);

    let best = { pitch: 0, cols: 2 };
    for (let c = 2; c <= 16; c++) {
      const rows = Math.ceil(m / c);
      const pitch = Math.min((W * 0.84) / c, (H * 0.78) / rows);
      if (pitch > best.pitch + 0.01) best = { pitch, cols: c };
    }
    this.cols = Math.min(best.cols, m);
    if (m < 2) this.cols = 1;
    this.rows = Math.ceil(m / this.cols);
    this.pitch = Math.min(best.pitch, Math.min(W, H) * 0.22);

    this.F = Math.min(H * 0.5, W * 0.36);   // focused cover size
    this.N = this.F * 0.64;                   // neighbour size
    this.focusY = H * 0.43;
    this.BASE = Math.ceil(Math.max(this.F, this.pitch * CONFIG.hoverSize, this.N));

    const gx0 = (W - this.cols * this.pitch) / 2;
    const gy0 = (H - this.rows * this.pitch) / 2 + H * 0.01;
    for (const t of this.tiles) {
      t.col = t.i % this.cols;
      t.row = Math.floor(t.i / this.cols);
      const inRow = t.row === this.rows - 1 ? m - t.row * this.cols : this.cols;
      const rowShift = ((this.cols - inRow) * this.pitch) / 2; // centre a partly filled last row
      t.gx = gx0 + rowShift + (t.col + 0.5) * this.pitch;
      t.gy = gy0 + (t.row + 0.5) * this.pitch;
      t.el.style.width = t.el.style.height = `${this.BASE}px`;
      t.el.style.marginLeft = t.el.style.marginTop = `${-this.BASE / 2}px`;
      if (snap) {
        t.x.snap(t.gx); t.y.snap(t.gy);
        t.s.snap(this.pitch * 0.86); t.o.snap(0); t.d.snap(0); t.e.snap(0); t.r.snap(0);
      }
    }
  }

  // ---------------------------------------------------------------- intro

  /** Called when the start screen is dismissed: bright full grid, then it collapses. */
  begin() {
    this.introStart = performance.now();
    this.scheduleIntro(this.introStart, this.introHold);
  }

  scheduleIntro(start, hold) {
    this.introStart = start;
    this.introEnd = start + hold;
    const reduce = matchMedia('(prefers-reduced-motion: reduce)').matches;
    for (const t of this.tiles) {
      const dc = Math.hypot(t.gx - this.W / 2, t.gy - this.H / 2) / this.pitch;
      if (reduce) { t.showAt = t.collapseAt = start; continue; }
      t.showAt = start + dc * 45;
      t.collapseAt = start + hold + dc * 60;
    }
    this.introEnd = Math.max(...this.tiles.map((t) => t.collapseAt), start) + 500;
  }

  get introDone() {
    return this.introStart !== null && performance.now() > this.introEnd;
  }

  // ---------------------------------------------------------- interaction

  setCursor(x, y, visible) {
    this.cursor.x = x; this.cursor.y = y; this.cursor.visible = visible;
  }

   hoveredTrack() {
    return this.hoverIdx >= 0 ? this.tiles[this.hoverIdx]?.track ?? null : null;
  }

  trackAt(px, py) {
    let bestD = Infinity, best = null;
    for (const t of this.tiles) {
      const d = Math.hypot(t.gx - px, t.gy - py);
      if (d < bestD) { bestD = d; best = t; }
    }
    return bestD <= CONFIG.hoverRadius * this.pitch ? best.track : null;
  }

  setPlaying(id, playing) {
    this.playingId = id;
    this.playing = playing;
  }

  focusedTrack() {
    return this.mode === 'focus' ? this.tiles[this.focusIdx]?.track ?? null : null;
  }

  /** Fly the album with this id to the centre. Returns false if it is not in the library. */
  focusTrackId(id) {
    const idx = this.all.findIndex((t) => t.id === id);
    if (idx < 0) return false;
    const page = Math.floor(idx / CONFIG.maxTiles);
    if (page !== this.page) this.buildPage(page);
    this.focusIdx = idx - page * CONFIG.maxTiles;
    this.mode = 'focus';
    return true;
  }

  exitFocus() {
    this.mode = 'grid';
    this.focusIdx = -1;
  }

  /** The track `delta` places from the focused one in library order (wrapping). */
  neighborTrack(delta) {
    const n = this.all.length;
    if (this.mode !== 'focus' || n < 2) return null;
    const g = this.page * CONFIG.maxTiles + this.focusIdx;
    return this.all[(((g + delta) % n) + n) % n];
  }

  changePage(delta) {
    if (this.pages < 2 || this.mode !== 'grid') return false;
    this.buildPage((this.page + delta + this.pages) % this.pages);
    return true;
  }

  /** Keyboard navigation: step the virtual hand to the neighbouring cell. Returns its pixel position. */
  nav(dx, dy) {
    if (this.mode !== 'grid' || !this.tiles.length) return null;
    let cur = this.tiles[this.hoverIdx];
    if (!cur) cur = this.tiles[0];
    else {
      const col = clamp(cur.col + dx, 0, this.cols - 1);
      const row = clamp(cur.row + dy, 0, this.rows - 1);
      cur = this.tiles[Math.min(row * this.cols + col, this.tiles.length - 1)];
    }
    return { x: cur.gx, y: cur.gy };
  }

  /** What is under the (pixel) cursor while a cover is focused? */
  hit(px, py) {
    if (this.mode !== 'focus') return null;
    const n = this.tiles.length;
    for (const t of this.tiles) {
      const off = this.offset(t.i, n);
      if (Math.abs(off) > 1) continue;
      const h = t.s.v / 2;
      if (Math.abs(px - t.x.v) <= h && Math.abs(py - t.y.v) <= h) {
        return { type: off === 0 ? 'center' : off < 0 ? 'prev' : 'next', tile: t };
      }
    }
    return null;
  }

  /** Where the title / progress block belongs under the focused cover. */
  metaPlacement() {
    return { x: this.W / 2, y: this.focusY + this.F / 2 + Math.max(16, this.H * 0.025), width: this.F };
  }

  offset(i, n) {
    let o = (i - this.focusIdx) % n;
    if (o < 0) o += n;
    if (o > n / 2) o -= n;
    return o;
  }

  // --------------------------------------------------------------- frame

  update(dt, now) {
    dt = Math.min(dt, 1 / 30);
    const n = this.tiles.length;

    // Which tile is the hand over?
    let hi = -1;
    if (this.mode === 'grid' && this.cursor.visible && now > this.introEnd - 450) {
      let bestD = Infinity;
      for (const t of this.tiles) {
        const d = Math.hypot(t.gx - this.cursor.x, t.gy - this.cursor.y);
        if (d < bestD) { bestD = d; hi = t.i; }
      }
      if (bestD > CONFIG.hoverRadius * this.pitch) hi = -1;
    }
    this.hoverIdx = hi;

        const sp = this.mode === 'focus' ? FOCUS : GRID;
    const posK = sp.pos[0], posC = damping(...sp.pos);
    const sizeK = sp.size[0], sizeC = damping(...sp.size);
    const fadeK = sp.fade[0], fadeC = damping(...sp.fade);
    for (const t of this.tiles) {
      this.aim(t, now, n);
      t.x.step(dt, posK, posC);
      t.y.step(dt, posK, posC);
      t.s.step(dt, sizeK, sizeC);
      t.o.step(dt, fadeK, fadeC);
      t.d.step(dt, fadeK, fadeC);
      t.e.step(dt, fadeK, fadeC);
      t.r.step(dt, fadeK, fadeC);
      this.paint(t);
    }
  }

  /** Set the spring targets for one tile. */
  aim(t, now, n) {
    const P = this.pitch;

    // Waiting for the start screen to go away.
    if (this.introStart === null) {
      t.x.t = t.gx; t.y.t = t.gy; t.s.t = P * 0.86; t.o.t = 0; t.d.t = 0; t.e.t = 0; t.r.t = 0; t.hot = false;
      return;
    }

    if (this.mode === 'focus') return this.aimFocus(t, n);

    t.x.t = t.gx;
    t.y.t = t.gy;
    t.e.t = 0;
    t.r.t = this.playing && t.track.id === this.playingId ? 1 : 0;
    t.hot = false;

    // Intro: tiles appear full-size and bright, then collapse outward from the centre.
    if (now < t.showAt) { t.s.t = P * 0.86; t.o.t = 0; t.d.t = 0; return; }
    if (now < t.collapseAt) { t.s.t = P * 0.98; t.o.t = 1; t.d.t = 0; return; }

    // Proximity swell: size follows a smoothstep of the hand distance.
    let e = 0;
    if (this.cursor.visible) {
      const d = Math.hypot(t.gx - this.cursor.x, t.gy - this.cursor.y) / P;
      e = smoothstep(clamp((CONFIG.influenceFar - d) / (CONFIG.influenceFar - CONFIG.influenceNear), 0, 1));
    }
    t.s.t = P * (CONFIG.restSize + (CONFIG.hoverSize - CONFIG.restSize) * e);
    t.o.t = CONFIG.restOpacity + (1 - CONFIG.restOpacity) * e;
    t.d.t = CONFIG.restShade * (1 - e);
    if (t.i === this.hoverIdx) { t.e.t = 1; t.hot = true; }
  }

  aimFocus(t, n) {
    const { W, N, F } = this;
    const cy = this.focusY;
    const off = this.offset(t.i, n);
    t.e.t = 0;
    t.r.t = 0;
    t.hot = false;
    if (off === 0) {
      t.x.t = W / 2; t.y.t = cy; t.s.t = F; t.o.t = 1; t.d.t = 0; t.hot = true;
    } else if (Math.abs(off) === 1) {
      // Previous / next album peek in from the screen edges, dimmed.
      t.x.t = off < 0 ? N * 0.3 : W - N * 0.3;
      t.y.t = cy; t.s.t = N; t.o.t = 1;
      const over = this.cursorOver(t);
      t.d.t = over ? 0.22 : 0.55;
    } else {
      t.x.t = off < 0 ? -N : W + N;
      t.y.t = cy; t.s.t = N * 0.7; t.o.t = 0; t.d.t = 0.8;
    }
  }

  cursorOver(t) {
    if (!this.cursor.visible) return false;
    const h = t.s.v / 2;
    return Math.abs(this.cursor.x - t.x.v) <= h && Math.abs(this.cursor.y - t.y.v) <= h;
  }

  paint(t) {
    const op = clamp(t.o.v, 0, 1);
    const vis = op > 0.01;
    if (vis !== t.vis) { t.el.style.visibility = vis ? 'visible' : 'hidden'; t.vis = vis; }
    if (!vis) return;
    const sc = Math.max(0.01, t.s.v) / this.BASE;
    const tr = `translate3d(${t.x.v.toFixed(2)}px,${t.y.v.toFixed(2)}px,0) scale(${sc.toFixed(4)})`;
    if (tr !== t.tr) { t.el.style.transform = tr; t.tr = tr; }
    const opS = op.toFixed(3);
    if (opS !== t.opS) { t.el.style.opacity = opS; t.opS = opS; }
    const sd = clamp(t.d.v, 0, 1).toFixed(3);
    if (sd !== t.sd) { t.shade.style.opacity = sd; t.sd = sd; }
    const ed = clamp(t.e.v, 0, 1).toFixed(3);
    if (ed !== t.ed) { t.edge.style.opacity = ed; t.ed = ed; }
    const rg = clamp(t.r.v, 0, 1).toFixed(3);
    if (rg !== t.rg) { t.ring.style.opacity = rg; t.rg = rg; }
      const z = Math.round(t.s.v / 8);
    if (z !== t.z) { t.el.style.zIndex = String(z); t.z = z; }
    if (t.hot !== t.hotApplied) { t.el.classList.toggle('hot', t.hot); t.hotApplied = t.hot; }
  }
}
