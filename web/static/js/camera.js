// Optional webcam backdrop (mirrored, like a mirror). It is purely cosmetic:
// if the camera is busy (for example your gesture tracker already holds it)
// or permission is denied, HandTune just keeps its dark background.

export class Camera {
  constructor(video) {
    this.video = video;
    this.stream = null;
    this.on = false;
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
      document.body.classList.add('cam-on');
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

  async toggle() {
    if (this.on) { this.stop(); return false; }
    return this.start();
  }
}
