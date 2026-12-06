# HandTune

## Run it

```sh
go run ./cmd/handtune                       # built-in demo library (generated art and music)
go run ./cmd/handtune -music ~/Music        # your own files: mp3 flac ogg opus m4a aac wav
```

Open <http://localhost:8080>, click **Start**. Requires Go 1.22+; no third-party modules.

| Flag | Default | |
|---|---|---|
| `-addr` | `127.0.0.1:8080` | listen address (`0.0.0.0:8080` exposes it to your network) |
| `-music` | empty | music folder; empty or no files found = demo library |
| `-demo` | false | force demo library |
| `-web` | embedded | serve the UI from a folder while developing |
| `-allow-origin` | | extra browser origins allowed to call the API |

Covers come from ID3 tags (MP3), `cover.jpg`/`folder.png` next to the files, or are
generated. Titles come from ID3, else `Artist - Title.ext` filenames.

## Your own songs

Put music in any folder and point HandTune at it:

```sh
go run ./cmd/handtune -music ~/Music        # or: HANDTUNE_MUSIC=~/Music
```


