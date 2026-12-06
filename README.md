# HandTune

## Run it

```sh
go run ./cmd/handtune                       # default Spotify playlist resolved via YouTube Music InnerTube
go run ./cmd/handtune -playlist <url-or-id> # another Spotify playlist via YouTube Music
go run ./cmd/handtune -music ~/Music        # your own files: mp3 flac ogg opus m4a aac wav
go run ./cmd/handtune -demo                 # built-in demo library (generated art and music)
```

Open <http://localhost:8080>, click **Start**. Requires Go 1.22+; no third-party modules.

| Flag | Default | |
|---|---|---|
| `-addr` | `127.0.0.1:8080` | listen address (`0.0.0.0:8080` exposes it to your network) |
| `-music` | empty | music folder; empty or no files found = Spotify/YouTube Music playlist (or demo) |
| `-playlist` | `37i9dQZF1DX3csziQj0d5b` | Spotify playlist URL or ID resolved via YouTube Music InnerTube |
| `-demo` | false | force demo library |
| `-web` | embedded | serve the UI from a folder while developing |
| `-allow-origin` | | extra browser origins allowed to call the API |

Covers come from ID3 tags (MP3), `cover.jpg`/`folder.png` next to the files, or are
generated. Titles come from ID3, else `Artist - Title.ext` filenames.

## Hand tracking in the browser

Click **Start** and allow the camera. Move your index finger to hover albums, **pinch** to pick,
**swipe right/left** for next/previous. Frames are processed on your device and never uploaded.

- Needs `http://localhost` or HTTPS (browsers only allow cameras there), so `-addr 0.0.0.0` on a LAN IP won't get camera access without HTTPS.
- The tracker loads MediaPipe from jsDelivr and the model from Google Storage on first use. To self-host and work offline, run `scripts/vendor-mediapipe.sh` once and rebuild.
- URL options: `?margin=0.1` (reach edges more easily), `?skeleton=0` (hide hand outline), `?camera=0` (hide the mirror but keep tracking), `?track=0` (no tracking).
- The Python bridge in `vision/` still works if you prefer it; both can't hold the same camera at once.
- Tests: `node --test web/test/recognizer.test.mjs` (pinch and swipe logic) and `go test ./...`.

## Your own songs

Put music in any folder and point HandTune at it:

```sh
go run ./cmd/handtune -music ~/Music        # or: HANDTUNE_MUSIC=~/Music
```


