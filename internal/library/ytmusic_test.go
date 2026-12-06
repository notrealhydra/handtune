package library

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExtractSpotifyPlaylistID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://open.spotify.com/playlist/37i9dQZF1DX3csziQj0d5b?si=abc&pi=123", "37i9dQZF1DX3csziQj0d5b"},
		{"https://open.spotify.com/embed/playlist/37i9dQZF1DX3csziQj0d5b", "37i9dQZF1DX3csziQj0d5b"},
		{"spotify:playlist:37i9dQZF1DX3csziQj0d5b", "37i9dQZF1DX3csziQj0d5b"},
		{"37i9dQZF1DX3csziQj0d5b", "37i9dQZF1DX3csziQj0d5b"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ExtractSpotifyPlaylistID(tc.in); got != tc.want {
			t.Errorf("ExtractSpotifyPlaylistID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestYTMusicScanCoverAndOrder(t *testing.T) {
	coverPNG := pngBytes(t, 40, 40)
	var coverHits, mediaHits atomic.Int32
	var seenParams string
	var offline atomic.Bool

	const baseURL = "https://mock.local"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/embed/playlist/testpl":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><script id="__NEXT_DATA__" type="application/json">{
				"props":{"pageProps":{"state":{"data":{"entity":{"trackList":[
					{"title":"Zebra Song","subtitle":"Zed Artist","duration":180000},
					{"title":"Alpha Song","subtitle":"Amy Artist","duration":125000}
				]}}}}}
			}</script></html>`)

		case r.URL.Path == "/youtubei/v1/search":
			var body struct {
				Query  string `json:"query"`
				Params string `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			seenParams = body.Params
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(body.Query, "Zebra") {
				// First result is karaoke, second is the real song — pickBestSong should pick the real song.
				_, _ = io.WriteString(w, `{"contents":{"tabbedSearchResultsRenderer":{"tabs":[{"tabRenderer":{"content":{"sectionListRenderer":{"contents":[{"musicShelfRenderer":{"contents":[
					{"musicResponsiveListItemRenderer":{
						"playlistItemData":{"videoId":"badKaraoke"},
						"flexColumns":[
							{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Zebra Song (Karaoke)"}]}}},
							{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Karaoke Band • 3:00"}]}}}
						],
						"thumbnail":{"musicThumbnailRenderer":{"thumbnail":{"thumbnails":[{"url":"`+baseURL+`/cover/bad.png=w120-h120-l90-rj"}]}}}
					}},
					{"musicResponsiveListItemRenderer":{
						"playlistItemData":{"videoId":"vidZebra123"},
						"flexColumns":[
							{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Zebra Song"}]}}},
							{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Zed Artist • Striped Album • 3:01"}]}}}
						],
						"thumbnail":{"musicThumbnailRenderer":{"thumbnail":{"thumbnails":[{"url":"`+baseURL+`/cover/zebra.png=w120-h120-l90-rj"}]}}}
					}}
				]}}]}}}}]}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"contents":{"contents":[
				{"musicResponsiveListItemRenderer":{
					"playlistItemData":{"videoId":"vidAlpha456"},
					"flexColumns":[
						{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Alpha Song"}]}}},
						{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Amy Artist • First LP • 2:05"}]}}}
					],
					"thumbnail":{"musicThumbnailRenderer":{"thumbnail":{"thumbnails":[{"url":"`+baseURL+`/cover/alpha.png=w120-h120-l90-rj"}]}}}
				}}
			]}}`)

		case strings.HasPrefix(r.URL.Path, "/cover/zebra.png"):
			coverHits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(coverPNG)

		case strings.HasPrefix(r.URL.Path, "/cover/alpha.png"):
			w.WriteHeader(http.StatusNotFound)

		case r.URL.Path == "/youtubei/v1/visitor_id":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"responseContext":{"visitorData":"testVisitor123"}}`)

		case r.URL.Path == "/youtubei/v1/player":
			switch r.Header.Get("X-YouTube-Client-Name") {
			case "101":
				var reqBody struct {
					VideoID string `json:"videoId"`
				}
				_ = json.NewDecoder(r.Body).Decode(&reqBody)
				if reqBody.VideoID == "vidAlpha456" {
					// Simulate VISIONOS rejecting an explicit track so fallback to IOS_PRODUCER (92) is exercised.
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Age restricted"}}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{
					"playabilityStatus":{"status":"OK"},
					"streamingData":{"adaptiveFormats":[
						{"itag":139,"url":"`+baseURL+`/media/low.m4a","mimeType":"audio/mp4; codecs=\"mp4a.40.5\"","bitrate":48000,"contentLength":"100"},
						{"itag":140,"url":"`+baseURL+`/media/high.m4a","mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":130000,"contentLength":"26"},
						{"itag":251,"url":"`+baseURL+`/media/opus.webm","mimeType":"audio/webm; codecs=\"opus\"","bitrate":145000,"contentLength":"100"}
					]}
				}`)
			case "92":
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{
					"playabilityStatus":{"status":"OK"},
					"streamingData":{"formats":[
						{"itag":18,"url":"`+baseURL+`/media/prog.mp4","mimeType":"video/mp4; codecs=\"avc1.42001E, mp4a.40.2\"","contentLength":"12"}
					]}
				}`)
			default:
				http.Error(w, "unexpected client header", http.StatusBadRequest)
			}

		case r.URL.Path == "/media/high.m4a":
			mediaHits.Add(1)
			payload := []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZ")
			http.ServeContent(w, r, "high.m4a", time.Unix(0, 0), bytes.NewReader(payload))

		case r.URL.Path == "/media/prog.mp4":
			payload := []byte("0123456789AB")
			http.ServeContent(w, r, "prog.mp4", time.Unix(0, 0), bytes.NewReader(payload))

		default:
			http.NotFound(w, r)
		}
	})

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if offline.Load() {
				return nil, context.DeadlineExceeded
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			return rec.Result(), nil
		}),
	}

	cacheDir := t.TempDir()
	ytm := &YTMusic{
		PlaylistURL:          "https://open.spotify.com/playlist/testpl?si=xyz",
		CacheDir:             cacheDir,
		HTTPClient:           client,
		SpotifyBaseURL:       baseURL,
		InnerTubeBaseURL:     baseURL,
		YouTubePlayerBaseURL: baseURL,
	}

	lib := New(ytm)
	if err := lib.Rescan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if seenParams != ytMusicSongsParam {
		t.Fatalf("expected songs-only InnerTube params %q, got %q", ytMusicSongsParam, seenParams)
	}
	tracks := lib.Tracks()
	if len(tracks) != 2 {
		t.Fatalf("want 2 tracks, got %d", len(tracks))
	}
	// Playlist order should be preserved (Zebra first, Alpha second, not alphabetical).
	if tracks[0].Title != "Zebra Song" || tracks[0].YouTubeID != "vidZebra123" || tracks[0].Album != "Striped Album" || tracks[0].Duration != 181 {
		t.Fatalf("track 0 mismatch: %+v", tracks[0])
	}
	if tracks[1].Title != "Alpha Song" || tracks[1].YouTubeID != "vidAlpha456" || tracks[1].Duration != 125 {
		t.Fatalf("track 1 mismatch: %+v", tracks[1])
	}

	// Cover should be fetched once and cached.
	data, mime, err := lib.Cover(tracks[0].ID, 0)
	if err != nil || mime != "image/png" || !bytes.Equal(data, coverPNG) {
		t.Fatalf("cover 0: mime=%q err=%v len=%d", mime, err, len(data))
	}
	_, _, _ = lib.Cover(tracks[0].ID, 0)
	if coverHits.Load() != 1 {
		t.Fatalf("expected 1 remote cover fetch due to cache, got %d", coverHits.Load())
	}

	// Missing remote cover falls back to generated SVG instead of erroring.
	svg, mime, err := lib.Cover(tracks[1].ID, 128)
	if err != nil || mime != "image/svg+xml" || !bytes.HasPrefix(svg, []byte("<svg")) {
		t.Fatalf("fallback cover: mime=%q err=%v", mime, err)
	}

	// OpenAudio should select the highest-bitrate audio/mp4 format and support seeking.
	au, err := lib.OpenAudio(tracks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer au.Close()
	if au.MIME != "audio/mp4" {
		t.Fatalf("audio MIME = %q, want audio/mp4", au.MIME)
	}
	size, err := au.Content.Seek(0, io.SeekEnd)
	if err != nil || size != 26 {
		t.Fatalf("seek end = %d, err=%v", size, err)
	}
	if _, err := au.Content.Seek(10, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(au.Content, buf); err != nil || string(buf) != "KLMNO" {
		t.Fatalf("range read = %q, err=%v", buf, err)
	}
	// A second range read on the same chunk should hit the in-memory chunk cache.
	if _, err := au.Content.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(au.Content, buf); err != nil || string(buf) != "ABCDE" {
		t.Fatalf("cached range read = %q, err=%v", buf, err)
	}
	if mediaHits.Load() != 1 {
		t.Fatalf("expected 1 upstream chunk fetch due to cache, got %d", mediaHits.Load())
	}

	// OpenAudio should fall back to IOS_PRODUCER progressive mp4 when VISIONOS rejects a track.
	au2, err := lib.OpenAudio(tracks[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer au2.Close()
	if au2.MIME != "video/mp4" {
		t.Fatalf("fallback MIME = %q, want video/mp4", au2.MIME)
	}

	// Second Scan should read from disk cache without hitting Spotify/InnerTube again.
	offline.Store(true)
	ytm2 := &YTMusic{
		PlaylistURL:          "testpl",
		CacheDir:             cacheDir,
		HTTPClient:           client,
		SpotifyBaseURL:       baseURL,
		InnerTubeBaseURL:     baseURL,
		YouTubePlayerBaseURL: baseURL,
	}
	cachedItems, err := ytm2.Scan(context.Background())
	if err != nil || len(cachedItems) != 2 {
		t.Fatalf("cached scan: len=%d err=%v", len(cachedItems), err)
	}
}

func TestValidateSourceURLAndYouTubeSources(t *testing.T) {
	valid := []string{
		"https://open.spotify.com/playlist/37i9dQZF1DX3csziQj0d5b?si=abc",
		"https://open.spotify.com/album/1NAmidJlEaVgA3MpcPFYGq",
		"https://open.spotify.com/track/3qhlB30KknSejmIvZZLjOD",
		"spotify:playlist:37i9dQZF1DX3csziQj0d5b",
		"https://music.youtube.com/playlist?list=PL12345",
		"https://music.youtube.com/watch?v=Kf5pXDhx5Vc&list=RDAMVMKf5pXDhx5Vc",
		"https://youtu.be/Kf5pXDhx5Vc",
	}
	for _, u := range valid {
		if err := ValidateSourceURL(u); err != nil {
			t.Errorf("ValidateSourceURL(%q) unexpected error: %v", u, err)
		}
	}
	for _, bad := range []string{"https://evil.example/playlist/1", "http://127.0.0.1:8080/foo", "https://open.spotify.com/user/abc"} {
		if err := ValidateSourceURL(bad); err == nil {
			t.Errorf("ValidateSourceURL(%q) expected error, got nil", bad)
		}
	}

	const baseURL = "https://mock.local"
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			switch r.URL.Path {
			case "/youtubei/v1/browse":
				rec.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(rec, `{
					"header":{"musicResponsiveHeaderRenderer":{
						"title":{"runs":[{"text":"Test Album"}]},
						"thumbnail":{"musicThumbnailRenderer":{"thumbnail":{"thumbnails":[{"url":"`+baseURL+`/album.jpg=w120-h120-l90-rj"}]}}}
					}},
					"contents":{"sectionListRenderer":{"contents":[{"musicShelfRenderer":{"contents":[
						{"musicResponsiveListItemRenderer":{
							"playlistItemData":{"videoId":"ytSong1"},
							"flexColumns":[
								{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Track One"}]}}},
								{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Some Artist"}]}}}
							],
							"fixedColumns":[
								{"musicResponsiveListItemFixedColumnRenderer":{"text":{"runs":[{"text":"3:20"}]}}}
							]
						}}
					]}}]}}
				}`)
			case "/youtubei/v1/next":
				rec.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(rec, `{"contents":{"singleColumnMusicWatchNextResultsRenderer":{"tabbedRenderer":{"watchNextTabbedResultsRenderer":{"tabs":[{"tabRenderer":{"content":{"musicQueueRenderer":{"content":{"playlistPanelRenderer":{"contents":[
					{"playlistPanelVideoRenderer":{
						"videoId":"Kf5pXDhx5Vc",
						"title":{"runs":[{"text":"End of Beginning"}]},
						"longBylineText":{"runs":[{"text":"Djo • DECIDE • 2022"}]},
						"lengthText":{"runs":[{"text":"2:40"}]},
						"thumbnail":{"thumbnails":[{"url":"`+baseURL+`/song.jpg=w120-h120-l90-rj"}]}
					}}
				]}}}}}}]}}}}}`)
			default:
				rec.WriteHeader(http.StatusNotFound)
			}
			return rec.Result(), nil
		}),
	}

	ytmBrowse := &YTMusic{
		PlaylistURL:      "https://music.youtube.com/playlist?list=OLAK5uy_abc",
		CacheDir:         t.TempDir(),
		HTTPClient:       client,
		InnerTubeBaseURL: baseURL,
	}
	items, err := ytmBrowse.Scan(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatalf("browse scan: len=%d err=%v", len(items), err)
	}
	if items[0].Track.YouTubeID != "ytSong1" || items[0].Track.Album != "Test Album" || items[0].Track.Duration != 200 || !strings.Contains(items[0].Ref, "=w544-h544-l90-rj") {
		t.Fatalf("browse item mismatch: %+v", items[0])
	}

	ytmNext := &YTMusic{
		PlaylistURL:      "https://music.youtube.com/watch?v=Kf5pXDhx5Vc",
		CacheDir:         t.TempDir(),
		HTTPClient:       client,
		InnerTubeBaseURL: baseURL,
	}
	nextItems, err := ytmNext.Scan(context.Background())
	if err != nil || len(nextItems) != 1 {
		t.Fatalf("next scan: len=%d err=%v", len(nextItems), err)
	}
	if nextItems[0].Track.Title != "End of Beginning" || nextItems[0].Track.Artist != "Djo" || nextItems[0].Track.Album != "DECIDE" || nextItems[0].Track.Duration != 160 {
		t.Fatalf("next item mismatch: %+v", nextItems[0])
	}
}

func TestDefaultPlaylistFallbackEmbed(t *testing.T) {
	ytm := &YTMusic{PlaylistURL: DefaultSpotifyPlaylist}
	items := ytm.loadDefaultFallback(musicSource{kind: srcSpotifyPlaylist, id: DefaultSpotifyPlaylist})
	if len(items) != 100 {
		t.Fatalf("expected 100 embedded fallback items, got %d", len(items))
	}
	if items[0].Track.YouTubeID == "" || items[0].Ref == "" {
		t.Fatalf("incomplete fallback item: %+v", items[0])
	}
}
