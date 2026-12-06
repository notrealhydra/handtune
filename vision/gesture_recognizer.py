from collections import deque
import math
import os
import time
import cv2

from gesture_controller import HandTracker


class GestureRecognizer:
    """Computes smoothed hand cursor, scale-invariant pinch, and horizontal swipes."""

    def __init__(
        self,
        smoothing_alpha: float = 0.35,
        pinch_on_threshold: float = 0.32,
        pinch_off_threshold: float = 0.42,
        swipe_window_sec: float = 0.25,
        swipe_min_dist: float = 0.22,
        swipe_cooldown_sec: float = 0.65,
    ):
        self.alpha = smoothing_alpha
        self.pinch_on = pinch_on_threshold
        self.pinch_off = pinch_off_threshold

        # Swipe settings
        self.swipe_window = swipe_window_sec
        self.swipe_min_dist = swipe_min_dist
        self.swipe_cooldown = swipe_cooldown_sec

        # Internal state
        self.smooth_x = None
        self.smooth_y = None
        self.is_pinching = False
        self.palm_history = deque()  # Stores (timestamp, norm_x, norm_y)
        self.last_swipe_time = 0.0

    @staticmethod
    def _distance(p1, p2) -> float:
        return math.hypot(p2[0] - p1[0], p2[1] - p1[1])

    def update(self, hand, frame_width: int, frame_height: int) -> dict:
        """Process one hand and return cursor, pinch, and swipe events."""
        now = time.monotonic()

        if hand is None:
            self.is_pinching = False
            self.palm_history.clear()
            return {
                "hand_present": False,
                "cursor_px": None,
                "cursor_norm": None,
                "pinch_ratio": None,
                "is_pinching": False,
                "pinch_clicked": False,
                "swipe": None,
            }

        landmarks = hand["landmarks"]
        wrist = (landmarks[0][1], landmarks[0][2])
        thumb_tip = (landmarks[4][1], landmarks[4][2])
        index_tip = (landmarks[8][1], landmarks[8][2])
        middle_mcp = (landmarks[9][1], landmarks[9][2])

        # 1. Smoothed cursor on Index Tip (8)
        if self.smooth_x is None:
            self.smooth_x, self.smooth_y = float(index_tip[0]), float(index_tip[1])
        else:
            self.smooth_x = self.alpha * index_tip[0] + (1.0 - self.alpha) * self.smooth_x
            self.smooth_y = self.alpha * index_tip[1] + (1.0 - self.alpha) * self.smooth_y

        cursor_px = (int(self.smooth_x), int(self.smooth_y))
        cursor_norm = (
            round(self.smooth_x / frame_width, 4),
            round(self.smooth_y / frame_height, 4),
        )

        # 2. Scale-invariant pinch ratio + hysteresis
        hand_scale = max(self._distance(wrist, middle_mcp), 1.0)
        pinch_dist = self._distance(thumb_tip, index_tip)
        pinch_ratio = pinch_dist / hand_scale

        was_pinching = self.is_pinching
        if not self.is_pinching and pinch_ratio < self.pinch_on:
            self.is_pinching = True
        elif self.is_pinching and pinch_ratio > self.pinch_off:
            self.is_pinching = False

        pinch_clicked = (not was_pinching) and self.is_pinching

        # 3. Swipe detection using normalized palm center
        palm_x_norm = ((wrist[0] + middle_mcp[0]) * 0.5) / frame_width
        palm_y_norm = ((wrist[1] + middle_mcp[1]) * 0.5) / frame_height

        self.palm_history.append((now, palm_x_norm, palm_y_norm))
        # Drop samples older than the sliding window
        while self.palm_history and (now - self.palm_history[0][0]) > self.swipe_window:
            self.palm_history.popleft()

        swipe_event = None
        cooldown_ready = (now - self.last_swipe_time) >= self.swipe_cooldown

        if cooldown_ready and not self.is_pinching and len(self.palm_history) >= 3:
            _, old_x, old_y = self.palm_history[0]
            dx = palm_x_norm - old_x
            dy = palm_y_norm - old_y

            if abs(dx) >= self.swipe_min_dist and abs(dx) > abs(dy) * 1.5:
                swipe_event = "SWIPE_RIGHT" if dx > 0 else "SWIPE_LEFT"
                self.last_swipe_time = now
                self.palm_history.clear()

        return {
            "hand_present": True,
            "cursor_px": cursor_px,
            "cursor_norm": cursor_norm,
            "thumb_px": thumb_tip,
            "index_px": index_tip,
            "pinch_ratio": pinch_ratio,
            "is_pinching": self.is_pinching,
            "pinch_clicked": pinch_clicked,
            "swipe": swipe_event,
        }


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

    click_count = 0
    track_number = 1
    swipe_banner = ""
    swipe_banner_until = 0.0
    prev_time = time.time()
    window_name = "Phase 4.2 - Cursor, Pinch & Swipe Test"

    print("Gesture test started. Press 'q', ESC, or click X to quit.")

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

            if state["pinch_clicked"]:
                click_count += 1

            if state["swipe"] == "SWIPE_RIGHT":
                track_number += 1
                swipe_banner = "SWIPE RIGHT -> NEXT SONG"
                swipe_banner_until = time.monotonic() + 0.7
            elif state["swipe"] == "SWIPE_LEFT":
                track_number = max(1, track_number - 1)
                swipe_banner = "<- SWIPE LEFT (PREV SONG)"
                swipe_banner_until = time.monotonic() + 0.7

            if state["hand_present"]:
                frame = tracker.draw(frame, hands, show_indices=False)

                cx, cy = state["cursor_px"]
                tx, ty = state["thumb_px"]
                ix, iy = state["index_px"]

                pinch_color = (0, 255, 0) if state["is_pinching"] else (0, 200, 255)
                cv2.line(frame, (tx, ty), (ix, iy), pinch_color, 3, cv2.LINE_AA)
                cv2.circle(frame, (cx, cy), 14, pinch_color, 3, cv2.LINE_AA)
                cv2.circle(frame, (cx, cy), 4, (255, 255, 255), -1, cv2.LINE_AA)

                status = "PINCHED" if state["is_pinching"] else "OPEN"
                cv2.putText(
                    frame,
                    f"State: {status} | Ratio: {state['pinch_ratio']:.2f}",
                    (20, 85),
                    cv2.FONT_HERSHEY_SIMPLEX,
                    0.85,
                    pinch_color,
                    2,
                    cv2.LINE_AA,
                )

            # Show swipe banner briefly when triggered
            if time.monotonic() < swipe_banner_until:
                cv2.putText(
                    frame,
                    swipe_banner,
                    (20, 140),
                    cv2.FONT_HERSHEY_SIMPLEX,
                    1.0,
                    (255, 100, 255),
                    3,
                    cv2.LINE_AA,
                )

            curr_time = time.time()
            fps = 1.0 / max(curr_time - prev_time, 1e-6)
            prev_time = curr_time

            cv2.putText(
                frame,
                f"FPS: {int(fps)} | Pinch Clicks: {click_count} | Track: #{track_number}",
                (20, 40),
                cv2.FONT_HERSHEY_SIMPLEX,
                0.85,
                (0, 255, 0),
                2,
                cv2.LINE_AA,
            )

            cv2.imshow(window_name, frame)

            key = cv2.waitKey(1) & 0xFF
            if (
                key == ord("q")
                or key == 27
                or cv2.getWindowProperty(window_name, cv2.WND_PROP_VISIBLE) < 1
            ):
                break
    finally:
        tracker.close()
        cap.release()
        cv2.destroyAllWindows()


if __name__ == "__main__":
    main()
