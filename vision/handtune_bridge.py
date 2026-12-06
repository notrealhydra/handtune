import json
import os
import time
import cv2
from websockets.sync.client import connect

from gesture_controller import HandTracker
from gesture_recognizer import GestureRecognizer

WS_URL = "ws://127.0.0.1:8080/ws"

class HandTuneClient:
    """Lightweight auto-reconnecting WebSocket client for HandTune."""

    def __init__(self, url: str = WS_URL):
        self.url = url
        self.ws = None
        self.last_attempt = 0.0

    @property
    def connected(self) -> bool:
        return self.ws is not None

    def ensure_connected(self):
        if self.ws is not None:
            return
        now = time.monotonic()
        if now - self.last_attempt < 1.5:
            return
        self.last_attempt = now
        try:
            self.ws = connect(self.url, open_timeout=1.0)
            print(f"[bridge] Connected to HandTune at {self.url}")
        except Exception as e:
            print(f"[bridge] Connection failed: {e}")
            self.ws = None


    def send(self, payload: dict):
        if self.ws is None:
            return
        try:
            self.ws.send(json.dumps(payload))
            # Drain any incoming server state messages without blocking
            try:
                self.ws.recv(timeout=0)
            except TimeoutError:
                pass
        except Exception:
            print("[bridge] Disconnected from HandTune. Retrying...")
            self.close()

    def close(self):
        if self.ws is not None:
            try:
                self.ws.close()
            except Exception:
                pass
            self.ws = None


def main():
    cap = cv2.VideoCapture(0)
    cap.set(cv2.CAP_PROP_FRAME_WIDTH, 1280)
    cap.set(cv2.CAP_PROP_FRAME_HEIGHT, 720)

    if not cap.isOpened():
        print("Error: Could not open webcam.")
        return

    base_dir = os.path.dirname(os.path.abspath(__file__))
    model_path = os.path.join(base_dir, "hand_landmarker.task")

    tracker = HandTracker(model_path=model_path, max_num_hands=1)
    recognizer = GestureRecognizer()
    client = HandTuneClient(WS_URL)

    was_visible = False
    prev_time = time.time()
    window_name = "HandTune Vision Bridge (Preview)"

    print("HandTune Vision Bridge running. Press 'q', ESC, or click X to quit.")

    try:
        while True:
            ret, frame = cap.read()
            if not ret:
                break

            frame = cv2.flip(frame, 1)
            h, w, _ = frame.shape

            hands = tracker.process(frame)
            active_hand = hands[0] if hands else None
            state = recognizer.update(active_hand, w, h)

            client.ensure_connected()

            # 1. Stream cursor + pinch state to HandTune
            if state["hand_present"]:
                nx, ny = state["cursor_norm"]
                client.send(
                    {
                        "type": "cursor",
                        "x": nx,
                        "y": ny,
                        "visible": True,
                        "pressed": state["is_pinching"],
                    }
                )
                was_visible = True
            elif was_visible:
                # Notify HandTune once when the hand leaves the frame
                client.send(
                    {
                        "type": "cursor",
                        "x": 0.0,
                        "y": 0.0,
                        "visible": False,
                        "pressed": False,
                    }
                )
                was_visible = False

            # 2. Send discrete swipe gestures
            if state["swipe"] == "SWIPE_LEFT":
                client.send({"type": "gesture", "name": "swipe_left"})
            elif state["swipe"] == "SWIPE_RIGHT":
                client.send({"type": "gesture", "name": "swipe_right"})

            # 3. Compact preview window (640x360) so you can keep the browser visible
            if state["hand_present"]:
                frame = tracker.draw(frame, hands, show_indices=False)
                cx, cy = state["cursor_px"]
                color = (0, 255, 0) if state["is_pinching"] else (0, 200, 255)
                cv2.circle(frame, (cx, cy), 14, color, 3, cv2.LINE_AA)

            curr_time = time.time()
            fps = 1.0 / max(curr_time - prev_time, 1e-6)
            prev_time = curr_time

            status_text = "CONNECTED" if client.connected else "WAITING FOR HANDTUNE..."
            status_color = (0, 255, 0) if client.connected else (0, 200, 255)

            preview = cv2.resize(frame, (640, 360))
            cv2.putText(
                preview,
                f"FPS: {int(fps)} | {status_text}",
                (12, 30),
                cv2.FONT_HERSHEY_SIMPLEX,
                0.7,
                status_color,
                2,
                cv2.LINE_AA,
            )

            cv2.imshow(window_name, preview)

            key = cv2.waitKey(1) & 0xFF
            if (
                key == ord("q")
                or key == 27
                or cv2.getWindowProperty(window_name, cv2.WND_PROP_VISIBLE) < 1
            ):
                break
    finally:
        client.close()
        tracker.close()
        cap.release()
        cv2.destroyAllWindows()


if __name__ == "__main__":
    main()
