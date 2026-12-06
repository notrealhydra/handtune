// HandTune UI configuration.
//
// Every value can be overridden from the URL, e.g.
//   http://localhost:8080/?camera=0&dwell=1500&mirror=1&tiles=48
// so you can tune it for your gesture setup without editing code.

const q = new URLSearchParams(location.search);
const num = (k, d) => (q.has(k) && Number.isFinite(+q.get(k)) ? +q.get(k) : d);
const flag = (k, d) => (q.has(k) ? !['0', 'false', 'off', 'no'].includes(q.get(k)) : d);

export const CONFIG = {
  // --- Grid look (all sizes are fractions of one grid cell, "the pitch") ---
  restSize: 0.3,        // tile size when the hand is far away
  hoverSize: 0.92,      // tile size directly under the hand
  influenceNear: 0.55,  // distance (in cells) within which tiles are fully grown
  influenceFar: 1.6,    // distance (in cells) beyond which tiles are fully shrunk
  restOpacity: 0.62,
  restShade: 0.5,       // 0..1 darkening of idle tiles
  hoverRadius: 0.8,     // how close (in cells) the hand must be to "hover" a tile
  maxTiles: num('tiles', 60), // tiles per page; bigger libraries are paged
  coverSize: 512,       // thumbnail resolution requested from the server

  // --- Intro animation ---
  introHoldMs: num('intro', 1100),

  // --- Input ---
  cursorSmoothing: num('smooth', 20), // gesture cursor follow speed (1/s); higher = snappier
  mouseSmoothing: 60,
  // Flip X if your gesture source reports raw (un-mirrored) camera coordinates.
  mirrorX: flag('mirror', false),
  // Auto-select after the hand rests on one album this long (0 = off). Handy if
  // your gesture set has no pinch/click.
  dwellMs: num('dwell', 0),
  // A moving cursor must slow below this (screen-widths per second) to count as resting.
  dwellSpeed: 0.12,
  // Hide the gesture cursor if no update arrives for this long (hand left the frame).
  handLostMs: 1200,
  selectDebounceMs: 350,

  // --- Background / audio ---
  camera: flag('camera', true),          // show the webcam mirror behind the grid
  tracking: flag('track', true),         // run hand tracking in the page (needs camera permission)
  skeleton: flag('skeleton', true),      // draw the tracked hand
  // Let the hand reach the screen edges while staying well inside the camera frame
  // (0.1 = the outer 10% of the frame on each side maps to the screen edge).
  trackMargin: num('margin', 0.08),
  // Self-hosted MediaPipe folder (vision_bundle.mjs, wasm/, hand_landmarker.task). Empty = auto.
  mediapipeBase: q.get('mpbase') || '',
  audio: flag('audio', true),   // set audio=0 on a second screen that should not play sound
  autostart: flag('autostart', false), // skip the start screen (needs a browser flag for sound, see README)
  volumeStep: 0.1,
  seekStep: 10,         // seconds for seek_forward / seek_back

  // --- Gesture vocabulary -------------------------------------------------
  // Left: the name your gesture system sends in {"type":"gesture","name":...}
  // swipe_right = hand moved toward the right of the screen = next.
  // Right: what the UI should do. Add your own names freely.
  // Actions: select, back, next, prev, playpause, volume_up, volume_down,
  //          seek_forward, seek_back, page_next, page_prev
  gestureMap: {
    // press / pick
    select: 'select', pinch: 'select', pinch_start: 'select', click: 'select', tap: 'select',
    point_select: 'select', grab: 'select',
    // leave the player
    back: 'back', palm: 'back', open_palm: 'back', cancel: 'back', release: 'back',
    // track / page navigation (swipe direction = direction the hand moves on screen)
    swipe_right: 'next', swipe_left: 'prev', next: 'next', prev: 'prev', previous: 'prev',
    swipe_up: 'page_next', swipe_down: 'page_prev',
    // transport
    fist: 'playpause', playpause: 'playpause', play_pause: 'playpause', toggle: 'playpause',
    thumbs_up: 'volume_up', thumbs_down: 'volume_down',
    volume_up: 'volume_up', volume_down: 'volume_down',
    seek_forward: 'seek_forward', seek_back: 'seek_back',
  },
};
