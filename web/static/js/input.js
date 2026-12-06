// Normalises every input source (gesture system, mouse/touch, keyboard) into
// two kinds of events:
//
//   cursor  { x, y, visible, pressed, source }   x,y in 0..1 of the screen
//   action  { name, value, source }              select, back, next, ...
//
// Gesture systems reach the UI in two ways:
//   1. over the Go backend's WebSocket (the usual way, see docs/GESTURE_PROTOCOL.md)
//   2. directly in the page through window.HandTune (for in-browser trackers)

import { CONFIG } from './config.js';

export class Input extends EventTarget {
  constructor(api) {
    super();
    this.api = api;
    this.pressed = false;
    this.lastSelect = 0;
    this.lastGestureAt = 0;

    api.on('cursor', (m) => this.gestureCursor(m));
    api.on('gesture', (m) => this.gesture(m));

    this.bindPointer();
    this.bindKeyboard();
    this.exposeGlobalApi();
  }

  emit(type, detail) {
    this.dispatchEvent(new CustomEvent(type, { detail }));
  }

  // ---- gesture system ----------------------------------------------------

  gestureCursor(m) {
    this.lastGestureAt = performance.now();
    let x = Number(m.x);
    const y = Number(m.y);
    if (!Number.isFinite(x) || !Number.isFinite(y)) return;
    if (CONFIG.mirrorX) x = 1 - x;
    const visible = m.visible !== false;
    const pressed = m.pressed === true;
    // A pinch/press that starts while the hand is visible acts as a click.
    if (pressed && !this.pressed && visible) this.requestSelect('gesture');
    this.pressed = pressed;
    this.emit('cursor', { x, y, visible, pressed, source: 'gesture' });
  }

  /** Cursor from the in-page tracker: already mirrored to match what the user sees. */
  trackerCursor(x, y, visible, pressed) {
    this.lastGestureAt = performance.now();
    if (pressed && !this.pressed && visible) this.requestSelect('gesture');
    this.pressed = pressed;
    this.emit('cursor', { x, y, visible, pressed, source: 'gesture' });
  }

  gesture(m) {
    this.lastGestureAt = performance.now();
    const name = String(m.name || '').toLowerCase();
    // A gesture can carry the hand position it happened at.
    if (Number.isFinite(m.x) && Number.isFinite(m.y)) {
      this.emit('cursor', { x: CONFIG.mirrorX ? 1 - m.x : m.x, y: m.y, visible: true, pressed: false, source: 'gesture' });
    }
    if (name === 'volume' && Number.isFinite(m.value)) {
      this.emit('action', { name: 'volume', value: m.value, source: 'gesture' });
      return;
    }
    const action = CONFIG.gestureMap[name];
    if (!action) {
      console.debug('[handtune] unmapped gesture:', name);
      return;
    }
    if (action === 'select') this.requestSelect('gesture');
    else this.emit('action', { name: action, value: m.value, source: 'gesture' });
  }

  /** Select with debouncing, so a gesture that sends both "pressed" and "pinch" counts once. */
  requestSelect(source) {
    const now = performance.now();
    if (now - this.lastSelect < CONFIG.selectDebounceMs) return;
    this.lastSelect = now;
    this.emit('action', { name: 'select', source });
  }

  // ---- mouse / touch -----------------------------------------------------

  bindPointer() {
    const move = (e) => {
      this.emit('cursor', { x: e.clientX / innerWidth, y: e.clientY / innerHeight, visible: true, pressed: false, source: 'mouse' });
    };
    addEventListener('pointermove', move);
    addEventListener('pointerdown', (e) => {
      if (e.button !== 0) return;
      move(e);
      this.emit('cursor', { x: e.clientX / innerWidth, y: e.clientY / innerHeight, visible: true, pressed: true, source: 'mouse' });
      this.requestSelect('mouse');
    });
    addEventListener('pointerup', (e) => {
      this.emit('cursor', { x: e.clientX / innerWidth, y: e.clientY / innerHeight, visible: e.pointerType === 'mouse', pressed: false, source: 'mouse' });
    });
    document.addEventListener('pointerleave', () => this.emit('cursor', { x: 0, y: 0, visible: false, pressed: false, source: 'mouse' }));
    addEventListener('contextmenu', (e) => {
      e.preventDefault();
      this.emit('action', { name: 'back', source: 'mouse' });
    });
    addEventListener('wheel', (e) => {
      if (Math.abs(e.deltaY) < 4) return;
      this.emit('action', { name: e.deltaY > 0 ? 'page_next' : 'page_prev', source: 'mouse' });
    }, { passive: true });
  }

  // ---- keyboard ----------------------------------------------------------

  bindKeyboard() {
    addEventListener('keydown', (e) => {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.target?.closest?.('input, textarea')) return;
      const k = e.key;
      const act = (name, extra) => { e.preventDefault(); this.emit('action', { name, source: 'keyboard', ...extra }); };
      switch (k) {
        case 'ArrowLeft': return act('nav', { dx: -1, dy: 0 });
        case 'ArrowRight': return act('nav', { dx: 1, dy: 0 });
        case 'ArrowUp': return act('nav', { dx: 0, dy: -1 });
        case 'ArrowDown': return act('nav', { dx: 0, dy: 1 });
        case 'Enter': e.preventDefault(); return this.requestSelect('keyboard');
        case ' ': return act('playpause');
        case 'Escape': case 'Backspace': return act('back');
        case 'n': case 'N': return act('next_track');
        case 'p': case 'P': return act('prev_track');
        case 'PageDown': return act('page_next');
        case 'PageUp': return act('page_prev');
        case '+': case '=': return act('volume_up');
        case '-': case '_': return act('volume_down');
        case ']': return act('seek_forward');
        case '[': return act('seek_back');
        case 'c': case 'C': return act('toggle_camera');
        case 'h': case 'H': case '?': return act('toggle_help');
        case 'f': case 'F': return act('fullscreen');
      }
    });
  }

  // ---- in-page API for browser-based trackers -----------------------------

  exposeGlobalApi() {
    window.HandTune = {
      /** Report the hand position. x,y are 0..1 of the screen (0,0 = top-left as the user sees it). */
      cursor: (x, y, visible = true, pressed = false) => this.gestureCursor({ x, y, visible, pressed }),
      /** Report a named gesture, e.g. HandTune.gesture('swipe_left'). */
      gesture: (name, value, x, y) => this.gesture({ name, value, x, y }),
    };
    // Same thing via DOM events: dispatchEvent(new CustomEvent('handtune:gesture', {detail:{name:'select'}}))
    addEventListener('handtune:cursor', (e) => this.gestureCursor(e.detail || {}));
    addEventListener('handtune:gesture', (e) => this.gesture(e.detail || {}));
  }
}
