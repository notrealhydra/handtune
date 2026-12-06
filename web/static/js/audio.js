// Renders the server's playback state through an <audio> element and reports
// progress back. The Go backend decides *what* plays; this decides how it
// sounds. Pass ?audio=0 to run a second window that never makes sound.

import { toast } from './ui.js';

export class AudioOut {
  constructor(audio, api, getTrack) {
    this.audio = audio;
    this.api = api;
    this.getTrack = getTrack;
    this.enabled = true;
    this.loadedId = null;
    this.seekRev = -1;
    this.lastReport = 0;
    this.state = null;

    audio.addEventListener('timeupdate', () => this.report(false));
    audio.addEventListener('loadedmetadata', () => this.report(true));
    audio.addEventListener('ended', () => {
      if (this.loadedId) api.cmd('ended', { id: this.loadedId });
    });
    audio.addEventListener('error', () => toast('Could not play that track'));
  }

  /** Current position/duration of the audio actually playing. */
  get position() { return this.audio.currentTime || 0; }
  get duration() { return Number.isFinite(this.audio.duration) ? this.audio.duration : 0; }

  report(force) {
    if (!this.enabled || !this.loadedId) return;
    const now = performance.now();
    if (!force && now - this.lastReport < 1000) return;
    this.lastReport = now;
    this.api.send({ type: 'progress', trackId: this.loadedId, position: this.position, duration: this.duration });
  }

  apply(st) {
    this.state = st;
    if (!this.enabled) return;
    const a = this.audio;
    a.volume = Math.min(1, Math.max(0, st.volume ?? 0.8));

    const trackChanged = st.trackId !== this.loadedId;
    const seeked = st.seekRev !== this.seekRev;
    this.seekRev = st.seekRev;

    if (trackChanged) {
      const t = this.getTrack(st.trackId);
      this.loadedId = st.trackId || null;
      if (!t) { a.removeAttribute('src'); a.load(); return; }
      a.src = t.streamUrl;
      const start = st.position || 0;
      if (start > 0) a.addEventListener('loadedmetadata', () => { a.currentTime = start; }, { once: true });
    } else if (seeked && Number.isFinite(st.position)) {
      a.currentTime = st.position;
    }

    if (st.playing && this.loadedId) {
      a.play().catch((err) => {
        if (err?.name === 'NotAllowedError') toast('Click once anywhere to allow sound');
      });
    } else {
      a.pause();
    }
  }

  seekTo(sec) {
    this.api.cmd('seek', { position: sec });
  }
}
