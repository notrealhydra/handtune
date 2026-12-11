// Small DOM widgets around the stage: the title + progress block, the
// now-playing pill, the connection chip and toasts. Everything is built with
// createElement/textContent, so track metadata can never inject markup.

export function fmtTime(sec) {
  if (!Number.isFinite(sec) || sec < 0) return '0:00';
  const s = Math.floor(sec);
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
}

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}

/** "Artist :: “Title”" with a thin progress line, shown under the focused cover. */
export class Meta {
  constructor(root) {
    this.root = root;
    this.artist = el('span', 'artist');
    this.title = el('span', 'title');
    const line = el('div', 'line');
    line.append(this.artist, el('span', 'sep', '::'), this.title);

    this.cur = el('span', 't', '0:00');
    this.dur = el('span', 't', '0:00');
    this.fill = el('i', 'fill');
    this.knob = el('i', 'knob');
    this.track = el('div', 'track');
    this.track.append(this.fill, this.knob);
    const bar = el('div', 'bar');
    bar.append(this.cur, this.track, this.dur);

    root.replaceChildren(line, bar);
    this.visible = false;
    this.lastPosKey = '';
  }

  setTrack(t) {
    this.artist.textContent = t ? t.artist : '';
    this.title.textContent = t ? `“${t.title}”` : '';
    this.lastPosKey = '';
    this.setProgress(0, t?.duration || 0);
  }

  setProgress(pos, dur) {
    const f = dur > 0 ? Math.min(1, Math.max(0, pos / dur)) : 0;
    const key = `${Math.round(f * 1000)}|${Math.floor(pos)}|${Math.floor(dur)}`;
    if (key === this.lastPosKey) return;
    this.lastPosKey = key;
    this.fill.style.width = `${f * 100}%`;
    this.knob.style.left = `${f * 100}%`;
    this.cur.textContent = fmtTime(pos);
    this.dur.textContent = dur > 0 ? fmtTime(dur) : '–:––';
  }

  place({ x, y, width }) {
    const w = Math.round(width);
    const px = Math.round(x - width / 2);
    const py = Math.round(y);
    const key = `${w}|${px}|${py}`;
    if (key === this.lastPlaceKey) return;
    this.lastPlaceKey = key;
    this.root.style.width = `${w}px`;
    this.root.style.transform = `translate3d(${px}px, ${py}px, 0)`;
  }
  

  show(v) {
    if (v === this.visible) return;
    this.visible = v;
    this.root.classList.toggle('show', v);
  }

  /** Hit-test the progress line (with generous vertical slack). Returns 0..1 or null. */
  seekFraction(px, py) {
    const r = this.track.getBoundingClientRect();
    if (!this.visible || r.width === 0) return null;
    if (py < r.top - 22 || py > r.bottom + 22 || px < r.left - 8 || px > r.right + 8) return null;
    return Math.min(1, Math.max(0, (px - r.left) / r.width));
  }
}

/** Pill shown in grid mode while something plays. */
export class NowPlaying {
  constructor(root) {
    this.root = root;
    this.img = new Image();
    this.img.alt = '';
    this.text = el('span', 'np-text');
    const eq = el('span', 'eq');
    eq.append(el('i'), el('i'), el('i'));
    root.replaceChildren(this.img, this.text, eq);
  }

  set(track, playing, visible) {
    const key = `${track?.id || ''}|${!!playing}|${!!visible}`;
    if (key === this.lastKey) return;
    this.lastKey = key;
    if (track) {
      if (this.trackId !== track.id) {
        this.img.src = `${track.coverUrl}?size=96`;
        this.trackId = track.id;
      }
      this.text.textContent = `${track.title} · ${track.artist}`;
    }
    this.root.classList.toggle('show', !!track && visible);
    this.root.classList.toggle('paused', !playing);
  }
}

export class Status {
  constructor(root) {
    this.dot = el('span', 'dot');
    this.txt = el('span', 'txt');
    root.replaceChildren(this.dot, this.txt);
    this.root = root;
  }

  set(kind, text) {
    this.root.dataset.kind = kind; // offline | idle | live
    this.txt.textContent = text;
  }
}

let toastTimer = 0;
export function toast(msg, ms = 3200) {
  const t = document.getElementById('toast');
  if (!t) return;
  t.textContent = msg;
  t.classList.add('show');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.remove('show'), ms);
}
