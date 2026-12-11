import { CONFIG } from './config.js';
import { Api } from './api.js';
import { Input } from './input.js';
import { Stage } from './stage.js';
import { Camera } from './camera.js';
import { HandTracker } from './tracker.js';
import { AudioOut } from './audio.js';
import { Meta, NowPlaying, Status, toast } from './ui.js';

const $ = (id) => document.getElementById(id);

const api = new Api();
const input = new Input(api);
const stage = new Stage($('stage'));
const camera = new Camera($('cam'), CONFIG.camera);
const meta = new Meta($('meta'));
const nowPlaying = new NowPlaying($('nowplaying'));
const status = new Status($('status'));
const cursorEl = $('cursor');

let tracks = [];
const byId = new Map();
let state = null;
let started = false;
let metaTrackId = null;
let trackerState = 'off'; // off | loading | ready | tracking | error | nocam
let trackerDetail = '';

const tracker = new HandTracker({
  video: $('cam'),
  canvas: $('hands'),
  onCursor: (x, y, visible, pressed) => input.trackerCursor(x, y, visible, pressed),
  onGesture: (name) => input.gesture({ name }),
  onStatus: (s, detail) => { trackerState = s; trackerDetail = detail || ''; updateStatus(); },
});

const audioOut = new AudioOut($('audio'), api, (id) => byId.get(id));
audioOut.enabled = CONFIG.audio;

// ------------------------------------------------------------ cursor model
// `tx,ty` is where the hand really is; `px,py` is the smoothed position the
// stage uses. Gesture trackers are jittery, so a little easing goes a long way.
const cur = { tx: 0, ty: 0, px: 0, py: 0, visible: false, pressed: false, source: 'mouse', lastUpdate: 0 };

input.addEventListener('cursor', (e) => {
  const c = e.detail;
  const now = performance.now();
  if (c.visible && !cur.visible) { // reappearing: do not sweep in from the old spot
    cur.px = c.x * innerWidth;
    cur.py = c.y * innerHeight;
  }
  cur.tx = c.x * innerWidth;
  cur.ty = c.y * innerHeight;
  cur.visible = c.visible;
  cur.pressed = c.pressed;
  cur.source = c.source;
  cur.lastUpdate = now;
});

// -------------------------------------------------------------- selection
let focusHistoryPushed = false;

function enterFocus(track) {
  const wasGrid = stage.mode !== 'focus';
  stage.focusTrackId(track.id);
  setMeta(track);
  if (wasGrid && !focusHistoryPushed) {
    history.pushState({ handtune: 'focus' }, '');
    focusHistoryPushed = true;
  }
}

function exitFocus(fromPopState = false) {
  if (stage.mode !== 'focus') return;
  stage.exitFocus();
  if (focusHistoryPushed) {
    focusHistoryPushed = false;
    if (!fromPopState) history.back();
  }
}

addEventListener('popstate', () => {
  if (stage.mode === 'focus') {
    exitFocus(true);
  } else {
    focusHistoryPushed = false;
  }
});

function setMeta(track) {
  if (metaTrackId === track.id) return;
  metaTrackId = track.id;
  meta.setTrack(track);
}

function currentDuration() {
  const t = stage.focusedTrack();
  if (audioOut.enabled && t && audioOut.loadedId === t.id && audioOut.duration > 0) return audioOut.duration;
  return state?.duration || t?.duration || 0;
}

function doSelect() {
  if (!started || !tracks.length) return;

  if (stage.mode === 'grid') {
    const t = stage.hoveredTrack();
    if (!t) return;
    enterFocus(t);
    if (state?.trackId === t.id) {
      if (!state.playing) api.cmd('resume'); // already loaded: just carry on
    } else {
      api.cmd('play', { id: t.id });
    }
    return;
  }

  // Focus mode: progress line seeks, side covers navigate, anything else toggles play/pause.
  const f = meta.seekFraction(cur.px, cur.py);
  if (f !== null) {
    const d = currentDuration();
    if (d > 0) audioOut.seekTo(f * d);
    return;
  }
  const hit = stage.hit(cur.px, cur.py);
  if (hit && hit.type !== 'center') {
    playTrack(hit.tile.track);
    return;
  }
  api.cmd('toggle');
}

function playTrack(t) {
  enterFocus(t);
  api.cmd('play', { id: t.id });
}

function step(delta) {
  if (stage.mode === 'focus') {
    const t = stage.neighborTrack(delta);
    if (t) playTrack(t);
  } else {
    api.cmd(delta > 0 ? 'next' : 'prev');
  }
}

function handleAction(a) {
  if (!started) return;
  switch (a.name) {
    case 'select': doSelect(); break;
    case 'back': exitFocus(); break;
    case 'next': if (stage.mode === 'focus') step(1); else if (stage.changePage(1)) toast(`Page ${stage.page + 1} / ${stage.pages}`, 1200); break;
    case 'prev': if (stage.mode === 'focus') step(-1); else if (stage.changePage(-1)) toast(`Page ${stage.page + 1} / ${stage.pages}`, 1200); break;
    case 'next_track': step(1); break;
    case 'prev_track': step(-1); break;
    case 'page_next': if (stage.changePage(1)) toast(`Page ${stage.page + 1} / ${stage.pages}`, 1200); break;
    case 'page_prev': if (stage.changePage(-1)) toast(`Page ${stage.page + 1} / ${stage.pages}`, 1200); break;
    case 'playpause': api.cmd('toggle'); break;
    case 'volume_up': api.cmd('volume', { delta: CONFIG.volumeStep }); break;
    case 'volume_down': api.cmd('volume', { delta: -CONFIG.volumeStep }); break;
    case 'volume': if (Number.isFinite(a.value)) api.cmd('volume', { volume: a.value }); break;
    case 'seek_forward': case 'seek_back': {
      const d = a.name === 'seek_forward' ? CONFIG.seekStep : -CONFIG.seekStep;
      const pos = audioOut.enabled ? audioOut.position : state?.position || 0;
      api.cmd('seek', { position: Math.max(0, pos + d) });
      break;
    }
    case 'nav': { // keyboard arrows
      if (stage.mode === 'focus') { if (a.dx) step(a.dx); break; }
      const p = stage.nav(a.dx, a.dy);
      if (p) {
        cur.visible = true; cur.source = 'keyboard'; cur.lastUpdate = performance.now();
        cur.tx = p.x; cur.ty = p.y;
      }
      break;
    }
    case 'toggle_camera':
      if (!camera.on) { camera.start().then((ok) => { if (ok && CONFIG.tracking) tracker.start(); }); break; }
      toast(camera.toggleVisible() ? 'Camera backdrop on' : 'Camera backdrop off', 1400);
      break;
    case 'toggle_help': document.body.classList.toggle('help'); break;
    case 'fullscreen':
      if (document.fullscreenElement) document.exitFullscreen();
      else document.documentElement.requestFullscreen?.().catch(() => {});
      break;
    default: break;
  }
}
input.addEventListener('action', (e) => handleAction(e.detail));

// ------------------------------------------------------------ server state

function onState(st) {
  state = st;
  audioOut.apply(st);
  const t = byId.get(st.trackId);
  stage.setPlaying(st.trackId, st.playing);
  if (t && stage.mode === 'focus' && stage.focusedTrack()?.id !== t.id) enterFocus(t);
  if (t) setMeta(t);
  nowPlaying.set(t, st.playing, stage.mode === 'grid');
}

api.on('state', (m) => onState(m.state));
api.on('library', () => loadLibrary());
api.on('open', () => updateStatus());
api.on('close', () => updateStatus());
api.on('error', (m) => console.warn('[handtune] server:', m.message));

async function loadLibrary() {
  const lib = await api.library();
  return applyLibrary(lib);
}

function applyLibrary(lib) {
  tracks = lib.tracks || [];
  byId.clear();
  tracks.forEach((t) => byId.set(t.id, t));
  stage.setTracks(tracks);
  document.body.classList.toggle('empty', tracks.length === 0);
  if (state) onState(state);
  return lib;
}

// ---------------------------------------------------------------- the loop

let last = performance.now();
let dwellMs = 0;
let dwellIdx = -1;

function frame(now) {
  const dt = Math.max(0.001, (now - last) / 1000);
  last = now;

  if (cur.source === 'gesture' && cur.visible && now - cur.lastUpdate > CONFIG.handLostMs) cur.visible = false;

  const k = cur.source === 'gesture' ? CONFIG.cursorSmoothing : CONFIG.mouseSmoothing;
  const a = 1 - Math.exp(-k * dt);
  const ox = cur.px, oy = cur.py;
  cur.px += (cur.tx - cur.px) * a;
  cur.py += (cur.ty - cur.py) * a;

  stage.setCursor(cur.px, cur.py, cur.visible && started);
  stage.update(dt, now);

  // Cursor ring
  cursorEl.style.transform = `translate3d(${cur.px.toFixed(1)}px,${cur.py.toFixed(1)}px,0)`;
  cursorEl.classList.toggle('on', cur.visible && started);
  cursorEl.classList.toggle('down', cur.pressed);

  // Dwell-to-select (optional): rest the hand on an album to pick it.
  let dwell = 0;
  if (CONFIG.dwellMs > 0 && stage.mode === 'grid' && cur.visible && stage.hoverIdx >= 0 && stage.introDone) {
    const speed = Math.hypot(cur.px - ox, cur.py - oy) / dt / innerWidth;
    if (stage.hoverIdx === dwellIdx && speed < CONFIG.dwellSpeed && dwellMs >= 0) dwellMs += dt * 1000;
    else if (stage.hoverIdx !== dwellIdx) { dwellIdx = stage.hoverIdx; dwellMs = 0; }
    dwell = Math.max(0, dwellMs) / CONFIG.dwellMs;
    if (dwell >= 1) { doSelect(); dwellMs = -1500; dwell = 0; }
  } else {
    dwellMs = Math.min(0, dwellMs) < 0 ? dwellMs + dt * 1000 : 0;
    if (stage.hoverIdx < 0) dwellIdx = -1;
  }
  cursorEl.style.setProperty('--dwell', dwell.toFixed(3));

  // Title + progress under the focused cover.
  const focused = stage.focusedTrack();
  meta.show(started && stage.mode === 'focus' && !!focused);
  if (focused) {
    meta.place(stage.metaPlacement());
    const useAudio = audioOut.enabled && audioOut.loadedId === focused.id && audioOut.duration > 0;
    const sameTrack = state?.trackId === focused.id;
    const pos = useAudio ? audioOut.position : sameTrack ? state.position : 0;
    const dur = useAudio ? audioOut.duration : sameTrack ? state.duration || focused.duration : focused.duration;
    meta.setProgress(pos, dur);
  }
  nowPlaying.set(state ? byId.get(state.trackId) : null, !!state?.playing, stage.mode === 'grid' && started);
  document.body.classList.toggle('focus', stage.mode === 'focus');

  requestAnimationFrame(frame);
}

function updateStatus() {
  const recent = input.lastGestureAt > 0 && performance.now() - input.lastGestureAt < 3000;
  if (!api.connected) status.set('offline', 'Server connection lost — retrying…');
  else if (trackerState === 'loading') status.set('idle', trackerDetail || 'Loading hand-tracking model…');
  else if (trackerState === 'error') status.set('offline', trackerDetail);
  else if (trackerState === 'nocam') status.set('idle', 'Camera unavailable · mouse and keyboard still work');
  else if (recent) status.set('live', trackerState === 'tracking' ? 'Hand tracking active' : 'Gesture input active');
  else if (trackerState === 'ready' || trackerState === 'tracking') status.set('idle', 'Hand tracking ready · show your hand to the camera');
  else status.set('idle', 'Connected · waiting for gesture input (mouse works too)');
}
setInterval(updateStatus, 500);

// -------------------------------------------------------------------- boot

async function start() {
  if (started) return;
  started = true;
  document.body.classList.add('started');
  stage.begin();
  // Camera permission is asked now, from the user's click. One stream feeds both
  // the mirror backdrop and the hand tracker.
  if (CONFIG.camera || CONFIG.tracking) {
    const ok = await camera.start();
    if (ok && CONFIG.tracking) tracker.start();
    else if (!ok && CONFIG.tracking) {
      trackerState = 'nocam';
      toast('Camera unavailable or blocked. Mouse and keyboard still work.', 4500);
      updateStatus();
    }
  }
}

let loadedSourceUrl = '';
let loadingSource = false;

async function applyCustomSource(url) {
  const trimmed = url.trim();
  if (!trimmed || trimmed === loadedSourceUrl || loadingSource) return true;
  const statusEl = $('source-status');
  const loadBtn = $('source-btn');
  const startBtn = $('start-btn');
  loadingSource = true;
  loadBtn.disabled = true;
  startBtn.disabled = true;
  statusEl.classList.remove('err');
  statusEl.textContent = 'Fetching songs…';
  try {
    const lib = await api.setSource(trimmed);
    applyLibrary(lib);
    loadedSourceUrl = trimmed;
    statusEl.textContent = `Loaded ${lib.count} ${lib.count === 1 ? 'song' : 'songs'}.`;
    return true;
  } catch (err) {
    statusEl.classList.add('err');
    statusEl.textContent = err?.message || 'Could not load that URL.';
    return false;
  } finally {
    loadingSource = false;
    loadBtn.disabled = false;
    startBtn.disabled = false;
  }
}

async function boot() {
  status.set('offline', 'Connecting…');
  try {
    const lib = await loadLibrary();
    const statusEl = $('source-status');
    if (lib?.count) statusEl.textContent = `${lib.count} songs ready`;
  } catch (err) {
    console.error(err);
    $('start-msg').textContent = 'Cannot reach the HandTune server. Is it running?';
    document.body.classList.add('failed');
    return;
  }
  api.connect();
  requestAnimationFrame(frame);

  document.body.classList.add('ready');
  $('source-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    await applyCustomSource($('source-url').value);
  });
  const go = async () => {
    if (loadingSource) return;
    const raw = $('source-url').value.trim();
    if (raw && raw !== loadedSourceUrl) {
      const ok = await applyCustomSource(raw);
      if (!ok) return;
    }
    await start();
  };
  $('start-btn').addEventListener('click', go);
  addEventListener('keydown', (e) => {
    if (started) return;
    if (e.target?.closest?.('input, textarea, button')) return;
    go();
  });
  if (CONFIG.autostart) start();
}

boot();
