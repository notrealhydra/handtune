package library

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultSpotifyPlaylist is the default Spotify playlist loaded into HandTune.
const DefaultSpotifyPlaylist = "37i9dQZF1DX3csziQj0d5b"

const (
	defaultSpotifyBase       = "https://open.spotify.com"
	defaultInnerTubeBase     = "https://music.youtube.com"
	defaultYouTubePlayerBase = "https://www.youtube.com"
	ytMusicSongsParam        = "EgWKAQIIAWoKEAMQBBAJEAoQBQ%3D%3D"
	ytMusicClientVer         = "1.20241201.01.00"
	ytMusicUserAgent         = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	ytVisionOSVer            = "0.1"
	ytVisionOSUserAgent      = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_6) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15"
	ytIOSProducerVer         = "0.10"
	ytIOSProducerUA          = "com.google.ios.youtubeproducer/0.10 (iPhone16,2; U; CPU iOS 18_6_2 like Mac OS X;)"
	ytStreamChunkBytes       = 512 * 1024
	ytMaxCachedChunks        = 16 // 16 * 512 KiB = 8 MiB max in-memory audio buffer
	ytCacheTTL               = 24 * time.Hour
	ytStreamTTL              = 30 * time.Minute
	ytVisitorTTL             = 1 * time.Hour
)

//go:embed default_playlist.json
var defaultPlaylistJSON []byte

var thumbSizePattern = regexp.MustCompile(`=w\d+-h\d+[^&]*`)

// YTMusic is a Provider that loads songs from a Spotify playlist and resolves
// each track to a YouTube Music song (with square album artwork) via InnerTube.
type YTMusic struct {
	PlaylistURL string       // Spotify playlist URL, URI, or ID; defaults to DefaultSpotifyPlaylist
	CacheDir    string       // optional directory for catalog/cover cache; defaults to UserCacheDir/handtune
	HTTPClient  *http.Client // optional HTTP client; defaults to 15s timeout

	// Overridable base URLs for tests.
	SpotifyBaseURL       string
	InnerTubeBaseURL     string
	YouTubePlayerBaseURL string

	mu             sync.Mutex
	apiCli         *http.Client
	streamCli      *http.Client
	covers         map[string]cachedCover
	coverInFlight  map[string]*flightCall[cachedCover]
	streamInFlight map[string]*flightCall[cachedStream]
	chunkInFlight  map[string]*flightCall[[]byte]
	sem            chan struct{}
	visitorData    string
	visitorAt      time.Time
	streams        map[string]cachedStream
	previews       map[string]string
	chunks         map[string][]byte
	chunkOrder     []string
}

type flightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

type cachedStream struct {
	url     string
	ua      string
	mime    string
	size    int64
	fetched time.Time
}

type cachedCover struct {
	data []byte
	mime string
}

func (y *YTMusic) Name() string { return "ytmusic" }

// PreserveOrder keeps tracks in Spotify playlist order instead of alphabetical.
func (y *YTMusic) PreserveOrder() bool { return true }

func (y *YTMusic) httpClient() *http.Client {
	if y.HTTPClient != nil {
		return y.HTTPClient
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.apiCli == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.MaxIdleConnsPerHost = 16
		y.apiCli = &http.Client{Timeout: 15 * time.Second, Transport: tr}
	}
	return y.apiCli
}

func (y *YTMusic) spotifyBase() string {
	if y.SpotifyBaseURL != "" {
		return strings.TrimRight(y.SpotifyBaseURL, "/")
	}
	return defaultSpotifyBase
}

func (y *YTMusic) innerTubeBase() string {
	if y.InnerTubeBaseURL != "" {
		return strings.TrimRight(y.InnerTubeBaseURL, "/")
	}
	return defaultInnerTubeBase
}

func (y *YTMusic) playerBase() string {
	if y.YouTubePlayerBaseURL != "" {
		return strings.TrimRight(y.YouTubePlayerBaseURL, "/")
	}
	return defaultYouTubePlayerBase
}

func (y *YTMusic) streamClient() *http.Client {
	if y.HTTPClient != nil {
		return y.HTTPClient
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.streamCli == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.ResponseHeaderTimeout = 15 * time.Second
		y.streamCli = &http.Client{Transport: tr}
	}
	return y.streamCli
}

func (y *YTMusic) cacheDir() string {
	if y.CacheDir != "" {
		return y.CacheDir
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "handtune")
}

// ExtractSpotifyPlaylistID parses a Spotify playlist URL, URI, or bare ID.
func ExtractSpotifyPlaylistID(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	src, err := parseMusicSource(raw)
	if err != nil {
		return ""
	}
	return src.id
}

type sourceKind string

const (
	srcSpotifyPlaylist sourceKind = "sp_playlist"
	srcSpotifyAlbum    sourceKind = "sp_album"
	srcSpotifyTrack    sourceKind = "sp_track"
	srcYTBrowse        sourceKind = "yt_browse"
	srcYTNext          sourceKind = "yt_next"
)

type musicSource struct {
	kind  sourceKind
	id    string
	extra string // playlistId for yt_next when &list=RD... is present
}

func (s musicSource) cacheKey() string {
	if s.extra != "" {
		return string(s.kind) + "_" + s.id + "_" + s.extra
	}
	return string(s.kind) + "_" + s.id
}

// ValidateSourceURL checks whether raw is a supported Spotify or YouTube Music
// URL (or bare Spotify playlist ID).
func ValidateSourceURL(raw string) error {
	_, err := parseMusicSource(raw)
	return err
}

func parseMusicSource(raw string) (musicSource, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return musicSource{kind: srcSpotifyPlaylist, id: DefaultSpotifyPlaylist}, nil
	}
	if len(s) > 512 {
		return musicSource{}, errors.New("URL is too long")
	}

	// Spotify URIs: spotify:playlist:ID, spotify:album:ID, spotify:track:ID
	if strings.HasPrefix(s, "spotify:") {
		parts := strings.Split(s, ":")
		if len(parts) >= 3 && parts[2] != "" {
			switch parts[1] {
			case "playlist":
				return musicSource{kind: srcSpotifyPlaylist, id: parts[2]}, nil
			case "album":
				return musicSource{kind: srcSpotifyAlbum, id: parts[2]}, nil
			case "track":
				return musicSource{kind: srcSpotifyTrack, id: parts[2]}, nil
			}
		}
		return musicSource{}, errors.New("unsupported Spotify URI")
	}

	// Bare ID (no scheme or slashes) -> Spotify playlist ID for CLI compatibility.
	if !strings.ContainsAny(s, ":/?# \t\n") {
		return musicSource{kind: srcSpotifyPlaylist, id: s}, nil
	}

	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return musicSource{}, errors.New("invalid URL")
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "open.spotify.com":
		path := strings.Trim(u.Path, "/")
		segs := strings.Split(path, "/")
		if len(segs) >= 2 && segs[0] == "embed" {
			segs = segs[1:]
		}
		// Handle locale prefixes like /intl-en/playlist/...
		if len(segs) >= 3 && strings.HasPrefix(segs[0], "intl-") {
			segs = segs[1:]
		}
		if len(segs) >= 2 && segs[1] != "" {
			switch segs[0] {
			case "playlist":
				return musicSource{kind: srcSpotifyPlaylist, id: segs[1]}, nil
			case "album":
				return musicSource{kind: srcSpotifyAlbum, id: segs[1]}, nil
			case "track":
				return musicSource{kind: srcSpotifyTrack, id: segs[1]}, nil
			}
		}
		return musicSource{}, errors.New("unsupported Spotify link (expected playlist, album, or track)")

	case host == "music.youtube.com" || host == "youtube.com" || host == "www.youtube.com" || host == "m.youtube.com":
		path := strings.Trim(u.Path, "/")
		q := u.Query()
		list := strings.TrimSpace(q.Get("list"))
		vid := strings.TrimSpace(q.Get("v"))
		if strings.HasPrefix(path, "browse/") {
			bid := strings.TrimPrefix(path, "browse/")
			if i := strings.IndexByte(bid, '/'); i >= 0 {
				bid = bid[:i]
			}
			if bid != "" {
				return musicSource{kind: srcYTBrowse, id: bid}, nil
			}
		}
		if list != "" && (vid == "" || (!strings.HasPrefix(list, "RD") && path == "playlist")) {
			return musicSource{kind: srcYTBrowse, id: normalizeBrowsePlaylistID(list)}, nil
		}
		if list != "" && !strings.HasPrefix(list, "RD") {
			return musicSource{kind: srcYTBrowse, id: normalizeBrowsePlaylistID(list)}, nil
		}
		if vid != "" {
			return musicSource{kind: srcYTNext, id: vid, extra: list}, nil
		}
		if list != "" {
			return musicSource{kind: srcYTBrowse, id: normalizeBrowsePlaylistID(list)}, nil
		}
		return musicSource{}, errors.New("unsupported YouTube Music link (expected playlist, album, or song)")

	case host == "youtu.be":
		vid := strings.Trim(u.Path, "/")
		if i := strings.IndexByte(vid, '/'); i >= 0 {
			vid = vid[:i]
		}
		if vid == "" {
			return musicSource{}, errors.New("missing video ID in youtu.be link")
		}
		list := strings.TrimSpace(u.Query().Get("list"))
		if list != "" && !strings.HasPrefix(list, "RD") {
			return musicSource{kind: srcYTBrowse, id: normalizeBrowsePlaylistID(list)}, nil
		}
		return musicSource{kind: srcYTNext, id: vid, extra: list}, nil
	}
	return musicSource{}, errors.New("unsupported URL: paste a Spotify or YouTube Music link")
}

func normalizeBrowsePlaylistID(id string) string {
	if strings.HasPrefix(id, "VL") || strings.HasPrefix(id, "MPREb_") || strings.HasPrefix(id, "UC") {
		return id
	}
	return "VL" + id
}

type spotifyTrack struct {
	Title        string `json:"title"`
	Subtitle     string `json:"subtitle"`
	Duration     int64  `json:"duration"` // milliseconds
	AudioPreview struct {
		URL string `json:"url"`
	} `json:"audioPreview"`
}

type cachedCatalog struct {
	PlaylistID string    `json:"playlistId"`
	FetchedAt  time.Time `json:"fetchedAt"`
	Items      []Item    `json:"items"`
}

func (y *YTMusic) Scan(ctx context.Context) ([]Item, error) {
	src, err := parseMusicSource(y.PlaylistURL)
	if err != nil {
		return nil, err
	}

	cacheFile := y.catalogCachePath(src.cacheKey())
	cached, cacheFresh := y.loadCatalogCache(cacheFile)
	if cacheFresh && len(cached) > 0 {
		return cached, nil
	}

	var items []Item
	switch src.kind {
	case srcSpotifyPlaylist, srcSpotifyAlbum, srcSpotifyTrack:
		spTracks, ferr := y.fetchSpotifyTracks(ctx, src)
		if ferr != nil {
			if len(cached) > 0 {
				return cached, nil
			}
			if fb := y.loadDefaultFallback(src); len(fb) > 0 {
				return fb, nil
			}
			return nil, ferr
		}
		if len(spTracks) == 0 {
			if len(cached) > 0 {
				return cached, nil
			}
			if fb := y.loadDefaultFallback(src); len(fb) > 0 {
				return fb, nil
			}
			return nil, errors.New("ytmusic: Spotify link contained no tracks")
		}
		var rerr error
		items, rerr = y.resolveAll(ctx, spTracks)
		if len(items) == 0 {
			if len(cached) > 0 {
				return cached, nil
			}
			if fb := y.loadDefaultFallback(src); len(fb) > 0 {
				return fb, nil
			}
			if rerr != nil {
				return nil, rerr
			}
		}
	case srcYTBrowse:
		items, err = y.fetchYouTubeBrowse(ctx, src.id)
		if err != nil {
			if len(cached) > 0 {
				return cached, nil
			}
			return nil, err
		}
	case srcYTNext:
		items, err = y.fetchYouTubeNext(ctx, src.id, src.extra)
		if err != nil {
			if len(cached) > 0 {
				return cached, nil
			}
			return nil, err
		}
	}

	if len(items) == 0 {
		if len(cached) > 0 {
			return cached, nil
		}
		return nil, errors.New("ytmusic: no songs found for that link")
	}
	y.saveCatalogCache(cacheFile, src.cacheKey(), items)
	return items, nil
}

func (y *YTMusic) loadDefaultFallback(src musicSource) []Item {
	if y.SpotifyBaseURL != "" || src.kind != srcSpotifyPlaylist || src.id != DefaultSpotifyPlaylist {
		return nil
	}
	var entries []struct {
		Ref        string `json:"Ref"`
		PreviewURL string `json:"PreviewURL"`
		Track      Track  `json:"Track"`
	}
	if err := json.Unmarshal(defaultPlaylistJSON, &entries); err != nil || len(entries) == 0 {
		return nil
	}
	items := make([]Item, 0, len(entries))
	y.mu.Lock()
	if y.previews == nil {
		y.previews = map[string]string{}
	}
	for _, e := range entries {
		if e.PreviewURL != "" {
			y.previews[e.Track.ID] = e.PreviewURL
		}
		items = append(items, Item{Ref: e.Ref, Track: e.Track})
	}
	y.mu.Unlock()
	return items
}

func (y *YTMusic) catalogCachePath(playlistID string) string {
	dir := y.cacheDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "ytm_"+sanitizeCacheKey(playlistID)+".json")
}

func sanitizeCacheKey(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, s)
}

func (y *YTMusic) loadCatalogCache(path string) (items []Item, fresh bool) {
	if path == "" {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var cat cachedCatalog
	if err := json.Unmarshal(raw, &cat); err != nil || len(cat.Items) == 0 {
		return nil, false
	}
	return cat.Items, time.Since(cat.FetchedAt) < ytCacheTTL
}

func (y *YTMusic) saveCatalogCache(path, playlistID string, items []Item) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(cachedCatalog{
		PlaylistID: playlistID,
		FetchedAt:  time.Now().UTC(),
		Items:      items,
	})
	if err != nil {
		return
	}
	_ = os.WriteFile(path, raw, 0o644)
}

func (y *YTMusic) fetchSpotifyTracks(ctx context.Context, src musicSource) ([]spotifyTrack, error) {
	kindPath := "playlist"
	switch src.kind {
	case srcSpotifyAlbum:
		kindPath = "album"
	case srcSpotifyTrack:
		kindPath = "track"
	}
	u := fmt.Sprintf("%s/embed/%s/%s", y.spotifyBase(), kindPath, src.id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ytMusicUserAgent)
	resp, err := y.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch spotify %s: %w", kindPath, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("spotify embed returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	jsonBytes, err := extractNextData(body)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Props struct {
			PageProps struct {
				State struct {
					Data struct {
						Entity struct {
							Title     string         `json:"title"`
							Subtitle  string         `json:"subtitle"`
							Duration  int64          `json:"duration"`
							Artists   []struct{ Name string `json:"name"` } `json:"artists"`
							TrackList []spotifyTrack `json:"trackList"`
						} `json:"entity"`
					} `json:"data"`
				} `json:"state"`
			} `json:"pageProps"`
		} `json:"props"`
	}
	if err := json.Unmarshal(jsonBytes, &doc); err != nil {
		return nil, fmt.Errorf("parse spotify __NEXT_DATA__: %w", err)
	}
	ent := doc.Props.PageProps.State.Data.Entity
	if src.kind == srcSpotifyTrack && len(ent.TrackList) == 0 && ent.Title != "" {
		names := make([]string, 0, len(ent.Artists))
		for _, a := range ent.Artists {
			if a.Name != "" {
				names = append(names, a.Name)
			}
		}
		artist := strings.Join(names, ", ")
		if artist == "" {
			artist = ent.Subtitle
		}
		return []spotifyTrack{{Title: ent.Title, Subtitle: artist, Duration: ent.Duration}}, nil
	}
	tracks := ent.TrackList
	for i := range tracks {
		if tracks[i].Subtitle == "" && ent.Subtitle != "" {
			tracks[i].Subtitle = ent.Subtitle
		}
	}
	return tracks, nil
}

func (y *YTMusic) postInnerTubeWebRemix(ctx context.Context, path string, body map[string]any) (any, error) {
	vd := y.getVisitorData(ctx)
	client := map[string]any{
		"clientName":    "WEB_REMIX",
		"clientVersion": ytMusicClientVer,
		"hl":            "en",
		"gl":            "US",
	}
	if vd != "" {
		client["visitorData"] = vd
	}
	body["context"] = map[string]any{"client": client}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	endpoint := y.innerTubeBase() + path + "?prettyPrint=false"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ytMusicUserAgent)
	req.Header.Set("Cookie", "SOCS=CAI")
	req.Header.Set("Origin", "https://music.youtube.com")
	req.Header.Set("Referer", "https://music.youtube.com/")
	if vd != "" {
		req.Header.Set("X-Goog-Visitor-Id", vd)
	}

	resp, err := y.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("innertube %s HTTP %d", path, resp.StatusCode)
	}
	var raw any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (y *YTMusic) fetchYouTubeBrowse(ctx context.Context, browseID string) ([]Item, error) {
	raw, err := y.postInnerTubeWebRemix(ctx, "/youtubei/v1/browse", map[string]any{"browseId": browseID})
	if err != nil {
		return nil, err
	}
	headerThumb, albumTitle := extractBrowseHeader(raw)
	var renderers []map[string]any
	collectSongRenderers(raw, &renderers, 200)

	items := make([]Item, 0, len(renderers))
	for i, r := range renderers {
		song := parseSongRenderer(r, spotifyTrack{})
		if song.VideoID == "" {
			continue
		}
		if song.Duration <= 0 {
			if cols, ok := r["fixedColumns"].([]any); ok && len(cols) > 0 {
				if d := parseClockDuration(runsText(nestedAny(cols[0], "musicResponsiveListItemFixedColumnRenderer", "text", "runs"))); d > 0 {
					song.Duration = d
				}
			}
		}
		if song.ThumbURL == "" {
			song.ThumbURL = headerThumb
		}
		if song.Album == "" && albumTitle != "" {
			song.Album = albumTitle
		}
		if song.Artist == "" {
			song.Artist = "YouTube Music"
		}
		id := fmt.Sprintf("ytm-%03d-%s", i+1, song.VideoID)
		items = append(items, Item{
			Ref: song.ThumbURL,
			Track: Track{
				ID:        id,
				Title:     song.Title,
				Artist:    song.Artist,
				Album:     song.Album,
				Duration:  song.Duration,
				StreamURL: "/api/tracks/" + id + "/stream",
				CoverURL:  "/api/tracks/" + id + "/cover",
				YouTubeID: song.VideoID,
			},
		})
	}
	return items, nil
}

func extractBrowseHeader(raw any) (thumbURL, title string) {
	header := nestedAny(raw, "header")
	if header == nil {
		header = nestedAny(raw, "contents")
	}
	var walk func(any)
	walk = func(node any) {
		if node == nil || (thumbURL != "" && title != "") {
			return
		}
		switch v := node.(type) {
		case map[string]any:
			if m, ok := v["musicResponsiveHeaderRenderer"].(map[string]any); ok {
				if title == "" {
					title = runsText(nestedAny(m, "title", "runs"))
				}
				if thumbURL == "" {
					thumbURL = lastThumbURL(nestedAny(m, "thumbnail", "musicThumbnailRenderer", "thumbnail", "thumbnails"))
				}
			}
			if m, ok := v["musicDetailHeaderRenderer"].(map[string]any); ok {
				if title == "" {
					title = runsText(nestedAny(m, "title", "runs"))
				}
				if thumbURL == "" {
					thumbURL = lastThumbURL(nestedAny(m, "thumbnail", "musicThumbnailRenderer", "thumbnail", "thumbnails"))
				}
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(header)
	return thumbURL, title
}

func (y *YTMusic) fetchYouTubeNext(ctx context.Context, videoID, playlistID string) ([]Item, error) {
	body := map[string]any{
		"videoId":                      videoID,
		"enablePersistentPlaylistPanel": true,
		"isAudioOnly":                  true,
	}
	if playlistID != "" {
		body["playlistId"] = playlistID
	}
	raw, err := y.postInnerTubeWebRemix(ctx, "/youtubei/v1/next", body)
	if err != nil {
		return nil, err
	}
	var panels []map[string]any
	collectRenderer(raw, "playlistPanelVideoRenderer", &panels, 100)

	items := make([]Item, 0, len(panels))
	for i, p := range panels {
		vid, _ := p["videoId"].(string)
		if vid == "" {
			continue
		}
		title := runsText(nestedAny(p, "title", "runs"))
		byline := runsText(nestedAny(p, "longBylineText", "runs"))
		if byline == "" {
			byline = runsText(nestedAny(p, "shortBylineText", "runs"))
		}
		artist, album, _ := parseSubtitleRuns(byline)
		// Strip trailing release year from "Artist • Album • 2022"
		if len(album) == 4 && isDigits(album) {
			album = ""
		}
		if artist == "" {
			artist = "YouTube Music"
		}
		dur := parseClockDuration(runsText(nestedAny(p, "lengthText", "runs")))
		thumb := lastThumbURL(nestedAny(p, "thumbnail", "thumbnails"))
		id := fmt.Sprintf("ytm-%03d-%s", i+1, vid)
		items = append(items, Item{
			Ref: thumb,
			Track: Track{
				ID:        id,
				Title:     title,
				Artist:    artist,
				Album:     album,
				Duration:  dur,
				StreamURL: "/api/tracks/" + id + "/stream",
				CoverURL:  "/api/tracks/" + id + "/cover",
				YouTubeID: vid,
			},
		})
	}
	return items, nil
}

func lastThumbURL(v any) string {
	thumbs, ok := v.([]any)
	if !ok || len(thumbs) == 0 {
		return ""
	}
	last, ok := thumbs[len(thumbs)-1].(map[string]any)
	if !ok {
		return ""
	}
	u, _ := last["url"].(string)
	return upgradeCoverURL(u)
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func extractNextData(htmlBytes []byte) ([]byte, error) {
	marker := []byte("__NEXT_DATA__")
	idx := bytes.Index(htmlBytes, marker)
	if idx < 0 {
		return nil, errors.New("spotify embed: __NEXT_DATA__ not found")
	}
	gt := bytes.IndexByte(htmlBytes[idx:], '>')
	if gt < 0 {
		return nil, errors.New("spotify embed: malformed __NEXT_DATA__ tag")
	}
	start := idx + gt + 1
	end := bytes.Index(htmlBytes[start:], []byte("</script>"))
	if end < 0 {
		return nil, errors.New("spotify embed: unclosed __NEXT_DATA__ script")
	}
	return htmlBytes[start : start+end], nil
}

func (y *YTMusic) resolveAll(ctx context.Context, spTracks []spotifyTrack) ([]Item, error) {
	type indexed struct {
		idx     int
		item    Item
		preview string
		err     error
		ok      bool
	}
	results := make([]indexed, len(spTracks))
	jobs := make(chan int, len(spTracks))
	for i := range spTracks {
		jobs <- i
	}
	close(jobs)

	workers := 10
	if len(spTracks) < workers {
		workers = len(spTracks)
	}
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				sp := spTracks[idx]
				song, err := y.searchSong(ctx, sp)
				if err != nil || song.VideoID == "" {
					results[idx].err = err
					continue
				}
				id := fmt.Sprintf("ytm-%03d-%s", idx+1, song.VideoID)
				dur := song.Duration
				if dur <= 0 && sp.Duration > 0 {
					dur = float64(sp.Duration) / 1000.0
				}
				results[idx] = indexed{
					idx:     idx,
					preview: sp.AudioPreview.URL,
					ok:      true,
					item: Item{
						Ref: song.ThumbURL,
						Track: Track{
							ID:        id,
							Title:     song.Title,
							Artist:    song.Artist,
							Album:     song.Album,
							Duration:  dur,
							StreamURL: "/api/tracks/" + id + "/stream",
							CoverURL:  "/api/tracks/" + id + "/cover",
							YouTubeID: song.VideoID,
						},
					},
				}
			}
		}()
	}
	wg.Wait()

	var firstErr error
	items := make([]Item, 0, len(spTracks))
	y.mu.Lock()
	if y.previews == nil {
		y.previews = map[string]string{}
	}
	for _, r := range results {
		if r.ok {
			if r.preview != "" {
				y.previews[r.item.Track.ID] = r.preview
			}
			items = append(items, r.item)
		} else if firstErr == nil && r.err != nil {
			firstErr = r.err
		}
	}
	y.mu.Unlock()
	return items, firstErr
}

type ytSongResult struct {
	VideoID  string
	Title    string
	Artist   string
	Album    string
	Duration float64
	ThumbURL string
}

func (y *YTMusic) searchSong(ctx context.Context, sp spotifyTrack) (ytSongResult, error) {
	query := strings.TrimSpace(sp.Title + " " + sp.Subtitle)
	raw, err := y.postInnerTubeWebRemix(ctx, "/youtubei/v1/search", map[string]any{
		"query":  query,
		"params": ytMusicSongsParam,
	})
	if err == nil {
		var renderers []map[string]any
		collectSongRenderers(raw, &renderers, 5)
		if len(renderers) > 0 {
			best := pickBestSong(renderers, sp)
			if best.VideoID != "" {
				return best, nil
			}
		}
		err = errors.New("no song results")
	}
	// Fallback to standard YouTube WEB search if music.youtube.com is blocked on a cloud IP.
	if y.InnerTubeBaseURL == "" {
		if fb, ferr := y.searchYouTubeWeb(ctx, sp); ferr == nil && fb.VideoID != "" {
			return fb, nil
		}
	}
	return ytSongResult{}, err
}

func (y *YTMusic) searchYouTubeWeb(ctx context.Context, sp spotifyTrack) (ytSongResult, error) {
	vd := y.getVisitorData(ctx)
	client := map[string]any{
		"clientName":    "WEB",
		"clientVersion": "2.20250101.00.00",
		"hl":            "en",
		"gl":            "US",
	}
	if vd != "" {
		client["visitorData"] = vd
	}
	payload, _ := json.Marshal(map[string]any{
		"context": map[string]any{"client": client},
		"query":   strings.TrimSpace(sp.Title + " " + sp.Subtitle + " official audio"),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, y.playerBase()+"/youtubei/v1/search?prettyPrint=false", bytes.NewReader(payload))
	if err != nil {
		return ytSongResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ytMusicUserAgent)
	req.Header.Set("Cookie", "SOCS=CAI")
	if vd != "" {
		req.Header.Set("X-Goog-Visitor-Id", vd)
	}
	resp, err := y.httpClient().Do(req)
	if err != nil {
		return ytSongResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ytSongResult{}, fmt.Errorf("youtube web search HTTP %d", resp.StatusCode)
	}
	var raw any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw); err != nil {
		return ytSongResult{}, err
	}
	var vids []map[string]any
	collectRenderer(raw, "videoRenderer", &vids, 3)
	for _, v := range vids {
		vid, _ := v["videoId"].(string)
		if vid == "" {
			continue
		}
		thumb := lastThumbURL(nestedAny(v, "thumbnail", "thumbnails"))
		if thumb == "" {
			thumb = "https://i.ytimg.com/vi/" + vid + "/hqdefault.jpg"
		}
		dur := parseClockDuration(runsText(nestedAny(v, "lengthText", "runs")))
		return ytSongResult{
			VideoID:  vid,
			Title:    sp.Title,
			Artist:   sp.Subtitle,
			Duration: dur,
			ThumbURL: thumb,
		}, nil
	}
	return ytSongResult{}, errors.New("no web video results")
}

func collectSongRenderers(node any, out *[]map[string]any, limit int) {
	collectRenderer(node, "musicResponsiveListItemRenderer", out, limit)
}

func collectRenderer(node any, key string, out *[]map[string]any, limit int) {
	if len(*out) >= limit || node == nil {
		return
	}
	switch v := node.(type) {
	case map[string]any:
		if r, ok := v[key].(map[string]any); ok {
			*out = append(*out, r)
			return
		}
		for _, child := range v {
			collectRenderer(child, key, out, limit)
			if len(*out) >= limit {
				return
			}
		}
	case []any:
		for _, child := range v {
			collectRenderer(child, key, out, limit)
			if len(*out) >= limit {
				return
			}
		}
	}
}

func pickBestSong(renderers []map[string]any, sp spotifyTrack) ytSongResult {
	var best ytSongResult
	bestScore := -1000
	spTitle := strings.ToLower(sp.Title)
	spArtist := strings.ToLower(sp.Subtitle)

	for i, r := range renderers {
		cand := parseSongRenderer(r, sp)
		if cand.VideoID == "" {
			continue
		}
		score := 10 - i // slight preference for higher InnerTube rank
		cTitle := strings.ToLower(cand.Title)
		cArtist := strings.ToLower(cand.Artist)
		if cTitle == spTitle {
			score += 20
		} else if strings.Contains(cTitle, spTitle) || strings.Contains(spTitle, cTitle) {
			score += 10
		}
		if spArtist != "" && (strings.Contains(cArtist, spArtist) || strings.Contains(spArtist, cArtist)) {
			score += 15
		}
		for _, bad := range []string{"karaoke", "instrumental", "tribute", "cover"} {
			if strings.Contains(cTitle, bad) && !strings.Contains(spTitle, bad) {
				score -= 25
			}
		}
		if cand.ThumbURL != "" {
			score += 5
		}
		if score > bestScore {
			bestScore = score
			best = cand
		}
	}
	return best
}

func parseSongRenderer(r map[string]any, sp spotifyTrack) ytSongResult {
	res := ytSongResult{
		Title:  sp.Title,
		Artist: sp.Subtitle,
	}
	if pid, ok := r["playlistItemData"].(map[string]any); ok {
		res.VideoID, _ = pid["videoId"].(string)
	}
	if res.VideoID == "" {
		res.VideoID = nestedString(r, "overlay", "musicItemThumbnailOverlayRenderer", "content", "musicPlayButtonRenderer", "playNavigationEndpoint", "watchEndpoint", "videoId")
	}

	if cols, ok := r["flexColumns"].([]any); ok {
		if len(cols) > 0 {
			if t := runsText(nestedAny(cols[0], "musicResponsiveListItemFlexColumnRenderer", "text", "runs")); t != "" {
				res.Title = t
			}
		}
		if len(cols) > 1 {
			sub := runsText(nestedAny(cols[1], "musicResponsiveListItemFlexColumnRenderer", "text", "runs"))
			artist, album, dur := parseSubtitleRuns(sub)
			if artist != "" {
				res.Artist = artist
			}
			if album != "" {
				res.Album = album
			}
			if dur > 0 {
				res.Duration = dur
			}
		}
	}

	res.ThumbURL = lastThumbURL(nestedAny(r, "thumbnail", "musicThumbnailRenderer", "thumbnail", "thumbnails"))
	return res
}

func upgradeCoverURL(u string) string {
	if strings.Contains(u, "=w") {
		return thumbSizePattern.ReplaceAllString(u, "=w544-h544-l90-rj")
	}
	return u
}

func parseSubtitleRuns(sub string) (artist, album string, dur float64) {
	raw := strings.Split(sub, "•")
	parts := make([]string, 0, len(raw))
	for _, p := range raw {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return "", "", 0
	}
	if d := parseClockDuration(parts[len(parts)-1]); d > 0 {
		dur = d
		parts = parts[:len(parts)-1]
	}
	// Strip leading category label if YouTube includes "Song"
	if len(parts) > 1 && strings.EqualFold(parts[0], "Song") {
		parts = parts[1:]
	}
	if len(parts) >= 1 {
		artist = parts[0]
	}
	if len(parts) >= 2 {
		album = parts[1]
	}
	return artist, album, dur
}

func parseClockDuration(s string) float64 {
	fields := strings.Split(strings.TrimSpace(s), ":")
	if len(fields) < 2 || len(fields) > 3 {
		return 0
	}
	var total int
	for _, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return 0
		}
		total = total*60 + n
	}
	return float64(total)
}

func runsText(v any) string {
	arr, ok := v.([]any)
	if !ok {
		return ""
	}
	var b strings.Builder
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			if s, ok := m["text"].(string); ok {
				b.WriteString(s)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func nestedAny(v any, keys ...string) any {
	cur := v
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	return cur
}

func nestedString(v any, keys ...string) string {
	s, _ := nestedAny(v, keys...).(string)
	return s
}

func (y *YTMusic) OpenAudio(it Item) (Audio, error) {
	videoID := it.Track.YouTubeID
	if videoID == "" {
		return Audio{}, errors.New("ytmusic: missing YouTube video ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	st, err := y.resolveStream(ctx, videoID)
	if err != nil {
		// If YouTube blocks the host IP (e.g. cloud datacenter), fall back to
		// Spotify's CDN preview MP3 if available for this track.
		if preview := y.getPreviewURL(it.Track.ID); preview != "" {
			if pst, perr := y.resolvePreviewStream(ctx, preview); perr == nil {
				y.mu.Lock()
				if y.streams == nil {
					y.streams = map[string]cachedStream{}
				}
				y.streams[videoID] = pst
				y.mu.Unlock()
				st = pst
				err = nil
			}
		}
		if err != nil {
			return Audio{}, err
		}
	}
	rs := &rangeReadSeeker{
		size: st.size,
		readChunk: func(chunkIdx int64) ([]byte, error) {
			return y.getStreamChunk(videoID, st, chunkIdx)
		},
	}
	ext := ".m4a"
	switch {
	case strings.Contains(st.mime, "mpeg"):
		ext = ".mp3"
	case strings.Contains(st.mime, "webm"):
		ext = ".webm"
	}
	return Audio{
		Content: rs,
		Name:    videoID + ext,
		ModTime: time.Unix(0, 0),
		MIME:    st.mime,
		Close:   func() error { return nil },
	}, nil
}

func (y *YTMusic) getPreviewURL(trackID string) string {
	y.mu.Lock()
	defer y.mu.Unlock()
	return y.previews[trackID]
}

func (y *YTMusic) resolvePreviewStream(ctx context.Context, previewURL string) (cachedStream, error) {
	size, err := y.probeContentLength(ctx, previewURL, ytMusicUserAgent)
	if err != nil || size <= 0 {
		return cachedStream{}, errors.New("ytmusic: preview stream unavailable")
	}
	return cachedStream{
		url:     previewURL,
		ua:      ytMusicUserAgent,
		mime:    "audio/mpeg",
		size:    size,
		fetched: time.Now(),
	}, nil
}

func (y *YTMusic) evictStream(videoID string) {
	y.mu.Lock()
	delete(y.streams, videoID)
	y.mu.Unlock()
}

func (y *YTMusic) getVisitorData(ctx context.Context) string {
	y.mu.Lock()
	if y.visitorData != "" && time.Since(y.visitorAt) < ytVisitorTTL {
		vd := y.visitorData
		y.mu.Unlock()
		return vd
	}
	y.mu.Unlock()

	payload, _ := json.Marshal(map[string]any{
		"context": map[string]any{
			"client": map[string]any{
				"clientName":    "WEB",
				"clientVersion": "2.20250101.00.00",
			},
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, y.playerBase()+"/youtubei/v1/visitor_id?prettyPrint=false", bytes.NewReader(payload))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := y.httpClient().Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var doc struct {
		ResponseContext struct {
			VisitorData string `json:"visitorData"`
		} `json:"responseContext"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return ""
	}
	if doc.ResponseContext.VisitorData != "" {
		y.mu.Lock()
		y.visitorData = doc.ResponseContext.VisitorData
		y.visitorAt = time.Now()
		y.mu.Unlock()
	}
	return doc.ResponseContext.VisitorData
}

func (y *YTMusic) resolveStream(ctx context.Context, videoID string) (cachedStream, error) {
	y.mu.Lock()
	if y.streams == nil {
		y.streams = map[string]cachedStream{}
	}
	if st, ok := y.streams[videoID]; ok && time.Since(st.fetched) < ytStreamTTL {
		y.mu.Unlock()
		return st, nil
	}
	if y.streamInFlight == nil {
		y.streamInFlight = map[string]*flightCall[cachedStream]{}
	}
	if call, ok := y.streamInFlight[videoID]; ok {
		y.mu.Unlock()
		select {
		case <-call.done:
			return call.val, call.err
		case <-ctx.Done():
			return cachedStream{}, ctx.Err()
		}
	}
	call := &flightCall[cachedStream]{done: make(chan struct{})}
	y.streamInFlight[videoID] = call
	y.mu.Unlock()

	st, err := y.resolveStreamUncached(ctx, videoID)
	call.val, call.err = st, err
	close(call.done)

	y.mu.Lock()
	delete(y.streamInFlight, videoID)
	if err == nil {
		if len(y.streams) > 512 {
			y.streams = map[string]cachedStream{}
		}
		y.streams[videoID] = st
	}
	y.mu.Unlock()
	return st, err
}

func (y *YTMusic) resolveStreamUncached(ctx context.Context, videoID string) (cachedStream, error) {
	visitorData := y.getVisitorData(ctx)
	profiles := []ytPlayerProfile{
		{
			clientName: "VISIONOS",
			clientVer:  ytVisionOSVer,
			clientID:   "101",
			userAgent:  ytVisionOSUserAgent,
			clientFields: map[string]any{
				"clientName":    "VISIONOS",
				"clientVersion": ytVisionOSVer,
				"osName":        "VISION_OS",
				"osVersion":     "1.3",
				"deviceMake":    "Apple",
				"deviceModel":   "RealityDevice14,1",
				"platform":      "MOBILE",
				"hl":            "en",
				"gl":            "US",
			},
		},
		{
			clientName: "IOS_PRODUCER",
			clientVer:  ytIOSProducerVer,
			clientID:   "92",
			userAgent:  ytIOSProducerUA,
			clientFields: map[string]any{
				"clientName":    "IOS_PRODUCER",
				"clientVersion": ytIOSProducerVer,
				"osName":        "iPhone",
				"osVersion":     "18.6.2.22G100",
				"deviceMake":    "Apple",
				"deviceModel":   "iPhone16,2",
				"hl":            "en",
				"gl":            "US",
			},
		},
	}

	var lastErr error
	for _, prof := range profiles {
		st, err := y.fetchPlayerStream(ctx, videoID, visitorData, prof)
		if err != nil {
			lastErr = err
			continue
		}
		return st, nil
	}
	if lastErr != nil {
		return cachedStream{}, lastErr
	}
	return cachedStream{}, errors.New("ytmusic: no playable audio stream found")
}

type ytPlayerProfile struct {
	clientName   string
	clientVer    string
	clientID     string
	userAgent    string
	clientFields map[string]any
}

func (y *YTMusic) fetchPlayerStream(ctx context.Context, videoID, visitorData string, prof ytPlayerProfile) (cachedStream, error) {
	clientObj := make(map[string]any, len(prof.clientFields)+1)
	for k, v := range prof.clientFields {
		clientObj[k] = v
	}
	if visitorData != "" {
		clientObj["visitorData"] = visitorData
	}
	payload, _ := json.Marshal(map[string]any{
		"context":        map[string]any{"client": clientObj},
		"videoId":        videoID,
		"contentCheckOk": true,
		"racyCheckOk":    true,
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, y.playerBase()+"/youtubei/v1/player?prettyPrint=false", bytes.NewReader(payload))
	if err != nil {
		return cachedStream{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", prof.userAgent)
	req.Header.Set("X-YouTube-Client-Name", prof.clientID)
	req.Header.Set("X-YouTube-Client-Version", prof.clientVer)
	if visitorData != "" {
		req.Header.Set("X-Goog-Visitor-Id", visitorData)
	}

	resp, err := y.httpClient().Do(req)
	if err != nil {
		return cachedStream{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return cachedStream{}, fmt.Errorf("ytmusic player (%s) HTTP %d", prof.clientName, resp.StatusCode)
	}

	var doc struct {
		PlayabilityStatus struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"playabilityStatus"`
		StreamingData struct {
			AdaptiveFormats []ytStreamFormat `json:"adaptiveFormats"`
			Formats         []ytStreamFormat `json:"formats"`
		} `json:"streamingData"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&doc); err != nil {
		return cachedStream{}, err
	}
	if doc.PlayabilityStatus.Status != "" && doc.PlayabilityStatus.Status != "OK" {
		return cachedStream{}, fmt.Errorf("ytmusic unplayable (%s/%s): %s", prof.clientName, doc.PlayabilityStatus.Status, doc.PlayabilityStatus.Reason)
	}

	best, ok := pickAudioFormat(doc.StreamingData.AdaptiveFormats)
	if !ok {
		best, ok = pickAudioFormat(doc.StreamingData.Formats)
	}
	if !ok {
		return cachedStream{}, fmt.Errorf("ytmusic (%s): no playable stream found", prof.clientName)
	}

	size, _ := strconv.ParseInt(best.ContentLength, 10, 64)
	if size <= 0 {
		if probed, err := y.probeContentLength(ctx, best.URL, prof.userAgent); err == nil && probed > 0 {
			size = probed
		}
	}
	if size <= 0 {
		return cachedStream{}, fmt.Errorf("ytmusic (%s): unknown stream content length", prof.clientName)
	}

	mime := best.MIMEType
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	if mime == "" {
		mime = "audio/mp4"
	}

	return cachedStream{
		url:     best.URL,
		ua:      prof.userAgent,
		mime:    mime,
		size:    size,
		fetched: time.Now(),
	}, nil
}

type ytStreamFormat struct {
	Itag          int    `json:"itag"`
	URL           string `json:"url"`
	MIMEType      string `json:"mimeType"`
	Bitrate       int    `json:"bitrate"`
	ContentLength string `json:"contentLength"`
}

func pickAudioFormat(formats []ytStreamFormat) (ytStreamFormat, bool) {
	var bestMP4, bestAny ytStreamFormat
	for _, f := range formats {
		if f.URL == "" || (!strings.HasPrefix(f.MIMEType, "audio/") && !strings.HasPrefix(f.MIMEType, "video/mp4")) {
			continue
		}
		if strings.HasPrefix(f.MIMEType, "audio/mp4") {
			if bestMP4.URL == "" || f.Bitrate > bestMP4.Bitrate {
				bestMP4 = f
			}
		}
		if strings.HasPrefix(f.MIMEType, "audio/") {
			if bestAny.URL == "" || f.Bitrate > bestAny.Bitrate {
				bestAny = f
			}
		}
	}
	if bestMP4.URL != "" {
		return bestMP4, true
	}
	if bestAny.URL != "" {
		return bestAny, true
	}
	// Fallback to progressive video/mp4 (e.g. IOS_PRODUCER itag 18) when no audio-only format exists.
	for _, f := range formats {
		if f.URL != "" && strings.HasPrefix(f.MIMEType, "video/mp4") {
			return f, true
		}
	}
	return ytStreamFormat{}, false
}

func (y *YTMusic) probeContentLength(ctx context.Context, streamURL, ua string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		return 0, err
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	req.Header.Set("Range", "bytes=0-0")
	resp, err := y.httpClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		if slash := strings.LastIndexByte(cr, '/'); slash >= 0 {
			if n, err := strconv.ParseInt(strings.TrimSpace(cr[slash+1:]), 10, 64); err == nil && n > 0 {
				return n, nil
			}
		}
	}
	return resp.ContentLength, nil
}

// getStreamChunk fetches and caches a 512 KiB audio chunk so overlapping
// browser Range probes and scrubbing avoid redundant upstream requests.
func (y *YTMusic) getStreamChunk(videoID string, st cachedStream, chunkIdx int64) ([]byte, error) {
	key := fmt.Sprintf("%s#%d", videoID, chunkIdx)
	y.mu.Lock()
	if y.chunks != nil {
		if data, ok := y.chunks[key]; ok {
			y.mu.Unlock()
			return data, nil
		}
	}
	if y.chunkInFlight == nil {
		y.chunkInFlight = map[string]*flightCall[[]byte]{}
	}
	if call, ok := y.chunkInFlight[key]; ok {
		y.mu.Unlock()
		<-call.done
		return call.val, call.err
	}
	call := &flightCall[[]byte]{done: make(chan struct{})}
	y.chunkInFlight[key] = call
	y.mu.Unlock()

	data, err := y.fetchStreamChunk(videoID, st, chunkIdx)
	call.val, call.err = data, err
	close(call.done)

	y.mu.Lock()
	delete(y.chunkInFlight, key)
	if err == nil && len(data) > 0 {
		if y.chunks == nil {
			y.chunks = map[string][]byte{}
		}
		if _, exists := y.chunks[key]; !exists {
			if len(y.chunkOrder) >= ytMaxCachedChunks {
				evict := y.chunkOrder[0]
				y.chunkOrder = y.chunkOrder[1:]
				delete(y.chunks, evict)
			}
			y.chunkOrder = append(y.chunkOrder, key)
		}
		y.chunks[key] = data
	}
	y.mu.Unlock()
	return data, err
}

func (y *YTMusic) fetchStreamChunk(videoID string, st cachedStream, chunkIdx int64) ([]byte, error) {
	start := chunkIdx * ytStreamChunkBytes
	end := start + ytStreamChunkBytes - 1
	if end >= st.size {
		end = st.size - 1
	}
	for attempt := 0; attempt < 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, st.url, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		if st.ua != "" {
			req.Header.Set("User-Agent", st.ua)
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		resp, err := y.streamClient().Do(req)
		if err != nil {
			cancel()
			return nil, err
		}
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
			data, rerr := io.ReadAll(io.LimitReader(resp.Body, ytStreamChunkBytes+1))
			_ = resp.Body.Close()
			cancel()
			return data, rerr
		}
		status := resp.StatusCode
		_ = resp.Body.Close()
		cancel()
		if status == http.StatusForbidden && attempt == 0 {
			y.evictStream(videoID)
			rctx, rcancel := context.WithTimeout(context.Background(), 15*time.Second)
			fresh, rerr := y.resolveStream(rctx, videoID)
			rcancel()
			if rerr == nil && fresh.size == st.size {
				st = fresh
				continue
			}
		}
		return nil, fmt.Errorf("ytmusic upstream stream HTTP %d", status)
	}
	return nil, errors.New("ytmusic: upstream chunk fetch failed")
}

// rangeReadSeeker adapts a chunked remote audio stream to io.ReadSeeker for
// http.ServeContent without keeping upstream HTTP connections open.
type rangeReadSeeker struct {
	size      int64
	readChunk func(chunkIdx int64) ([]byte, error)
	pos       int64
}

func (r *rangeReadSeeker) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.pos + offset
	case io.SeekEnd:
		next = r.size + offset
	default:
		return 0, errors.New("ytmusic: invalid whence")
	}
	if next < 0 {
		return 0, errors.New("ytmusic: negative seek position")
	}
	r.pos = next
	return r.pos, nil
}

func (r *rangeReadSeeker) Read(p []byte) (int, error) {
	if r.pos >= r.size {
		return 0, io.EOF
	}
	chunkIdx := r.pos / ytStreamChunkBytes
	chunkOff := int(r.pos % ytStreamChunkBytes)
	data, err := r.readChunk(chunkIdx)
	if err != nil {
		return 0, err
	}
	if chunkOff >= len(data) {
		return 0, io.EOF
	}
	n := copy(p, data[chunkOff:])
	r.pos += int64(n)
	return n, nil
}

// Cover fetches and caches the track's YouTube Music album artwork, falling
// back to a generated SVG if no remote artwork is reachable.
func (y *YTMusic) Cover(it Item) ([]byte, string, error) {
	if it.Ref == "" {
		return CoverSVG(it.Track.ID, it.Track.Title, it.Track.Artist), "image/svg+xml", nil
	}

	y.mu.Lock()
	if y.covers == nil {
		y.covers = map[string]cachedCover{}
	}
	if c, ok := y.covers[it.Track.ID]; ok {
		y.mu.Unlock()
		return c.data, c.mime, nil
	}
	if y.coverInFlight == nil {
		y.coverInFlight = map[string]*flightCall[cachedCover]{}
	}
	if call, ok := y.coverInFlight[it.Track.ID]; ok {
		y.mu.Unlock()
		<-call.done
		if call.err != nil {
			return CoverSVG(it.Track.ID, it.Track.Title, it.Track.Artist), "image/svg+xml", nil
		}
		return call.val.data, call.val.mime, nil
	}
	if y.sem == nil {
		y.sem = make(chan struct{}, 8)
	}
	call := &flightCall[cachedCover]{done: make(chan struct{})}
	y.coverInFlight[it.Track.ID] = call
	sem := y.sem
	y.mu.Unlock()

	data, mime, err := y.fetchCover(it.Track.ID, it.Ref, sem)
	call.val = cachedCover{data: data, mime: mime}
	call.err = err
	close(call.done)

	y.mu.Lock()
	delete(y.coverInFlight, it.Track.ID)
	if err == nil && len(data) > 0 {
		if len(y.covers) >= 64 {
			y.covers = map[string]cachedCover{}
		}
		y.covers[it.Track.ID] = cachedCover{data: data, mime: mime}
	}
	y.mu.Unlock()

	if err != nil || len(data) == 0 {
		return CoverSVG(it.Track.ID, it.Track.Title, it.Track.Artist), "image/svg+xml", nil
	}
	return data, mime, nil
}

func (y *YTMusic) fetchCover(id, imgURL string, sem chan struct{}) ([]byte, string, error) {
	if data, mime, ok := y.loadCoverDisk(id); ok {
		return data, mime, nil
	}

	sem <- struct{}{}
	defer func() { <-sem }()

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", ytMusicUserAgent)
	resp, err := y.httpClient().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("cover HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || len(data) == 0 {
		return nil, "", fmt.Errorf("read cover: %w", err)
	}
	mime := resp.Header.Get("Content-Type")
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	if mime == "" || mime == "application/octet-stream" {
		mime = http.DetectContentType(data)
	}
	y.saveCoverDisk(id, data)
	return data, mime, nil
}

func (y *YTMusic) coverDiskPath(id string) string {
	dir := y.cacheDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "covers", sanitizeCacheKey(id)+".img")
}

func (y *YTMusic) loadCoverDisk(id string) ([]byte, string, bool) {
	p := y.coverDiskPath(id)
	if p == "" {
		return nil, "", false
	}
	data, err := os.ReadFile(p)
	if err != nil || len(data) == 0 {
		return nil, "", false
	}
	return data, http.DetectContentType(data), true
}

func (y *YTMusic) saveCoverDisk(id string, data []byte) {
	p := y.coverDiskPath(id)
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(p, data, 0o644)
}
