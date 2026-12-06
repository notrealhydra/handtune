// Optional webcam backdrop (mirrored, like a mirror). It is purely cosmetic:
// if the camera is busy (for example your gesture tracker already holds it)
// or permission is denied, HandTune just keeps its dark background.

export class Camera {
  constructor(video, visible = true) {
    this.video = video;
    this.stream = null;
    this.on = false;      // stream running
    this.visible = visible; // backdrop shown (tracking works either way)
  }

  setVisible(v) {
    this.visible = v;
    document.body.classList.toggle('cam-on', v && this.on);
  }

  async start() {
    if (this.on) return true;
    if (!navigator.mediaDevices?.getUserMedia) return false;
    try {
      this.stream = await navigator.mediaDevices.getUserMedia({
        video: { facingMode: 'user', width: { ideal: 1280 }, height: { ideal: 720 } },
        audio: false,
      });
      this.video.srcObject = this.stream;
      await this.video.play().catch(() => {});
      this.on = true;
      this.setVisible(this.visible);
      return true;
    } catch (err) {
      console.info('[handtune] camera backdrop unavailable:', err?.name || err);
      return false;
    }
  }

  stop() {
    this.stream?.getTracks().forEach((t) => t.stop());
    this.stream = null;
    this.video.srcObject = null;
    this.on = false;
    document.body.classList.remove('cam-on');
  }

  /** Show or hide the backdrop without interrupting hand tracking. Returns the new visibility. */
  toggleVisible() {
    this.setVisible(!this.visible);
    return this.visible;
  }
}
