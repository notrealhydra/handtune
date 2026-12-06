// Talks to the Go backend: REST for the library, a WebSocket for everything live.

export class Api extends EventTarget {
  constructor() {
    super();
    this.ws = null;
    this.retry = 0;
    this.connected = false;
    this.closed = false;
  }

  async library() {
    const r = await fetch('/api/library', { cache: 'no-store' });
    if (!r.ok) throw new Error(`library: HTTP ${r.status}`);
    return r.json();
  }

  async post(path, body) {
    const r = await fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const data = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(data?.error || `${path}: HTTP ${r.status}`);
    return data;
  }

  async setSource(url) {
    return this.post('/api/source', { url });
  }

  connect() {
    if (this.closed) return;
    const proto = location.protocol === 'https:' ? 'wss' : 'ws';
    const ws = new WebSocket(`${proto}://${location.host}/ws`);
    this.ws = ws;
    ws.onopen = () => {
      this.retry = 0;
      this.connected = true;
      this.dispatchEvent(new CustomEvent('open'));
    };
    ws.onmessage = (ev) => {
      let m;
      try { m = JSON.parse(ev.data); } catch { return; }
      if (m && typeof m.type === 'string') this.dispatchEvent(new CustomEvent(m.type, { detail: m }));
    };
    ws.onclose = () => {
      const was = this.connected;
      this.connected = false;
      if (was) this.dispatchEvent(new CustomEvent('close'));
      if (this.closed) return;
      const delay = Math.min(5000, 400 * 2 ** this.retry++);
      setTimeout(() => this.connect(), delay);
    };
    ws.onerror = () => ws.close();
  }

  on(type, fn) {
    this.addEventListener(type, (e) => fn(e.detail, e));
  }

  /** Send a JSON message if the socket is open. Returns whether it was sent. */
  send(obj) {
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(obj));
      return true;
    }
    return false;
  }

  /**
   * Run a playback command (play, pause, toggle, next, prev, seek, volume...).
   * Uses the socket when open and falls back to REST so the UI still works if
   * the socket is momentarily down.
   */
  async cmd(action, args = {}) {
    if (this.send({ type: 'cmd', action, ...args })) return;
    const route = { play: 'play', pause: 'pause', resume: 'resume', toggle: 'toggle', next: 'next', prev: 'prev', seek: 'seek', volume: 'volume' }[action];
    if (!route) return;
    await this.post(`/api/${route}`, Object.keys(args).length ? args : undefined);
  }
}
