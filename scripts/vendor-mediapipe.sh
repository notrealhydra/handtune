#!/usr/bin/env sh
# Self-host MediaPipe so HandTune works offline and makes no third-party requests.
# Run once from the repo root (needs npm + curl), then rebuild: go build ./cmd/handtune
set -eu
VER=0.10.14
DEST=web/static/vendor/mediapipe
mkdir -p "$DEST/wasm"
TMP=$(mktemp -d)
( cd "$TMP" && npm pack "@mediapipe/tasks-vision@$VER" >/dev/null && tar xzf ./*.tgz )
cp "$TMP/package/vision_bundle.mjs" "$DEST/"
cp "$TMP/package/wasm/"* "$DEST/wasm/"
rm -rf "$TMP"
curl -fL -o "$DEST/hand_landmarker.task" \
  https://storage.googleapis.com/mediapipe-models/hand_landmarker/hand_landmarker/float16/1/hand_landmarker.task
echo "Done: $DEST"
