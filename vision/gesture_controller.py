import os
import time
import cv2
import mediapipe as mp


class HandTracker:
    """Tracks up to 2 hands and draws bounding boxes, skeleton lines, and landmark indices."""

    FINGERTIP_IDS = {4, 8, 12, 16, 20}  # Thumb, Index, Middle, Ring, Pinky tips

    HAND_CONNECTIONS = [
        (0, 1), (1, 2), (2, 3), (3, 4),        # Thumb
        (0, 5), (5, 6), (6, 7), (7, 8),        # Index
        (5, 9), (9, 10), (10, 11), (11, 12),   # Middle
        (9, 13), (13, 14), (14, 15), (15, 16), # Ring
        (13, 17), (0, 17), (17, 18), (18, 19), (19, 20),  # Pinky & palm
    ]

    def __init__(
        self,
        model_path: str = "hand_landmarker.task",
        max_num_hands: int = 2,
        min_detection_confidence: float = 0.6,
        min_tracking_confidence: float = 0.6,
    ):
        if not os.path.exists(model_path):
            raise FileNotFoundError(
                f"Model file '{model_path}' not found. Download it into this folder first."
            )

        BaseOptions = mp.tasks.BaseOptions
        HandLandmarker = mp.tasks.vision.HandLandmarker
        HandLandmarkerOptions = mp.tasks.vision.HandLandmarkerOptions
        RunningMode = mp.tasks.vision.RunningMode

        options = HandLandmarkerOptions(
            base_options=BaseOptions(model_asset_path=model_path),
            running_mode=RunningMode.VIDEO,
            num_hands=max_num_hands,
            min_hand_detection_confidence=min_detection_confidence,
            min_hand_presence_confidence=min_detection_confidence,
            min_tracking_confidence=min_tracking_confidence,
        )
        self.landmarker = HandLandmarker.create_from_options(options)
        self._last_timestamp_ms = -1

    def process(self, frame):
        """Detect hands in a BGR frame and return pixel landmarks and bounding boxes."""
        h, w, _ = frame.shape
        rgb_frame = cv2.cvtColor(frame, cv2.COLOR_BGR2RGB)
        mp_image = mp.Image(image_format=mp.ImageFormat.SRGB, data=rgb_frame)

        timestamp_ms = int(time.monotonic() * 1000)
        if timestamp_ms <= self._last_timestamp_ms:
            timestamp_ms = self._last_timestamp_ms + 1
        self._last_timestamp_ms = timestamp_ms

        result = self.landmarker.detect_for_video(mp_image, timestamp_ms)

        detected_hands = []
        if result.hand_landmarks and result.handedness:
            for hand_landmarks, handedness in zip(
                result.hand_landmarks, result.handedness
            ):
                label = handedness[0].category_name
                score = handedness[0].score

                landmarks_px = []
                x_coords = []
                y_coords = []

                for idx, lm in enumerate(hand_landmarks):
                    px = int(lm.x * w)
                    py = int(lm.y * h)
                    landmarks_px.append((idx, px, py, lm.z))
                    x_coords.append(px)
                    y_coords.append(py)

                pad = 20
                bbox = (
                    max(0, min(x_coords) - pad),
                    max(0, min(y_coords) - pad),
                    min(w, max(x_coords) + pad),
                    min(h, max(y_coords) + pad),
                )

                detected_hands.append(
                    {
                        "label": label,
                        "score": score,
                        "landmarks": landmarks_px,
                        "bbox": bbox,
                    }
                )

        return detected_hands

    def draw(self, frame, detected_hands, show_indices: bool = True):
        """Draw bounding boxes, finger connections, landmark dots, and index numbers."""
        for hand in detected_hands:
            x1, y1, x2, y2 = hand["bbox"]
            landmarks = hand["landmarks"]

            cv2.rectangle(frame, (x1, y1), (x2, y2), (0, 255, 180), 2)

            header = f"{hand['label']} ({hand['score']:.2f})"
            cv2.putText(
                frame,
                header,
                (x1, max(25, y1 - 10)),
                cv2.FONT_HERSHEY_SIMPLEX,
                0.7,
                (0, 255, 180),
                2,
                cv2.LINE_AA,
            )

            for start_idx, end_idx in self.HAND_CONNECTIONS:
                _, sx, sy, _ = landmarks[start_idx]
                _, ex, ey, _ = landmarks[end_idx]
                cv2.line(frame, (sx, sy), (ex, ey), (255, 200, 0), 2, cv2.LINE_AA)

            for idx, px, py, _ in landmarks:
                is_tip = idx in self.FINGERTIP_IDS
                color = (0, 100, 255) if is_tip else (255, 255, 255)
                radius = 7 if is_tip else 4
                cv2.circle(frame, (px, py), radius, color, -1, cv2.LINE_AA)

                if show_indices:
                    cv2.putText(
                        frame,
                        str(idx),
                        (px + 6, py - 6),
                        cv2.FONT_HERSHEY_SIMPLEX,
                        0.45,
                        (255, 255, 255),
                        1,
                        cv2.LINE_AA,
                    )

        return frame

    def close(self):
        self.landmarker.close()


def main():
    cap = cv2.VideoCapture(0)
    cap.set(cv2.CAP_PROP_FRAME_WIDTH, 1280)
    cap.set(cv2.CAP_PROP_FRAME_HEIGHT, 720)

    if not cap.isOpened():
        print("Error: Could not open webcam.")
        return

    base_dir = os.path.dirname(os.path.abspath(__file__))
    model_path = os.path.join(base_dir, "hand_landmarker.task")
    tracker = HandTracker(model_path=model_path, max_num_hands=2)

    prev_time = time.time()

    print("Hand tracking started. Press 'q' or ESC to quit.")

    try:
        while True:
            ret, frame = cap.read()
            if not ret:
                print("Error: Failed to grab frame.")
                break

            frame = cv2.flip(frame, 1)

            hands = tracker.process(frame)
            frame = tracker.draw(frame, hands, show_indices=True)

            curr_time = time.time()
            fps = 1.0 / max(curr_time - prev_time, 1e-6)
            prev_time = curr_time

            cv2.putText(
                frame,
                f"FPS: {int(fps)}",
                (20, 40),
                cv2.FONT_HERSHEY_SIMPLEX,
                1.0,
                (0, 255, 0),
                2,
                cv2.LINE_AA,
            )

            cv2.imshow("Hand Tracking - Boxes, Skeleton & Indices", frame)

            key = cv2.waitKey(1) & 0xFF
            if key == ord("q") or key == 27:
                break
    finally:
        tracker.close()
        cap.release()
        cv2.destroyAllWindows()


if __name__ == "__main__":
    main()
