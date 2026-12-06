// Package library indexes playable tracks from one or more Providers and
// serves their audio and cover art.
package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrNotFound is returned when a track ID is unknown.
var ErrNotFound = errors.New("library: track not found")

// Track is the public description of one playable song.
type Track struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	Artist    string  `json:"artist"`
	Album     string  `json:"album"`
	Duration  float64 `json:"duration"` // seconds; 0 when unknown until first played
	StreamURL string  `json:"streamUrl"`
	CoverURL  string  `json:"coverUrl"`
	YouTubeID string  `json:"youtubeId,omitempty"`
}

// Item is a Track plus the provider-private reference needed to open it.
type Item struct {
	Track Track
	Ref   string
}

// Audio is an opened audio stream. Content must support seeking so HTTP range
// requests (needed for scrubbing) work.
type Audio struct {
	Content io.ReadSeeker
	Name    string
	ModTime time.Time
	MIME    string
	Close   func() error
}

// Provider is a source of music. Implement it to add new back ends
// (for example a remote streaming service).
type Provider interface {
	Name() string
	Scan(ctx context.Context) ([]Item, error)
	OpenAudio(it Item) (Audio, error)
	// Cover returns raw image bytes and their MIME type.
	Cover(it Item) ([]byte, string, error)
}

// Library merges the tracks of its providers.
type Library struct {
	providers []Provider

	mu    sync.RWMutex
	items []Item
	owner []Provider
	index map[string]int

	thumbs thumbCache
}

// New creates a Library; call Rescan to populate it.
func New(providers ...Provider) *Library {
	return &Library{providers: providers, index: map[string]int{}, thumbs: thumbCache{m: map[string][]byte{}}}
}

type orderPreserver interface {
	PreserveOrder() bool
}

// Rescan rebuilds the index from all providers. A failing provider is reported
// in the returned error but does not prevent the others from loading.
func (l *Library) Rescan(ctx context.Context) error {
	l.mu.RLock()
	provs := append([]Provider(nil), l.providers...)
	l.mu.RUnlock()
	return l.scanAndCommit(ctx, provs, false)
}

// LoadProviders scans a new set of providers and replaces the library only if
// at least one track is found, keeping the previous library intact on failure.
func (l *Library) LoadProviders(ctx context.Context, providers ...Provider) error {
	return l.scanAndCommit(ctx, providers, true)
}

func (l *Library) scanAndCommit(ctx context.Context, providers []Provider, requireNonEmpty bool) error {
	var (
		items  []Item
		owners []Provider
		errs   []error
	)
	for _, p := range providers {
		found, err := p.Scan(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p.Name(), err))
		}
		for _, it := range found {
			items = append(items, it)
			owners = append(owners, p)
		}
	}
	if requireNonEmpty && len(items) == 0 {
		if err := errors.Join(errs...); err != nil {
			return err
		}
		return errors.New("library: no tracks found")
	}
	preserveOrder := false
	if len(providers) == 1 {
		if op, ok := providers[0].(orderPreserver); ok && op.PreserveOrder() {
			preserveOrder = true
		}
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	if !preserveOrder {
		// Stable, human-friendly order: artist, album, title.
		sort.SliceStable(order, func(a, b int) bool {
			x, y := items[order[a]].Track, items[order[b]].Track
			if k1, k2 := strings.ToLower(x.Artist), strings.ToLower(y.Artist); k1 != k2 {
				return k1 < k2
			}
			if k1, k2 := strings.ToLower(x.Album), strings.ToLower(y.Album); k1 != k2 {
				return k1 < k2
			}
			return strings.ToLower(x.Title) < strings.ToLower(y.Title)
		})
	}
	sortedItems := make([]Item, len(items))
	sortedOwners := make([]Provider, len(items))
	index := make(map[string]int, len(items))
	for i, o := range order {
		sortedItems[i], sortedOwners[i] = items[o], owners[o]
		index[sortedItems[i].Track.ID] = i
	}

	l.mu.Lock()
	l.providers = append([]Provider(nil), providers...)
	l.items, l.owner, l.index = sortedItems, sortedOwners, index
	l.mu.Unlock()
	l.thumbs.reset()
	return errors.Join(errs...)
}

// Tracks returns a copy of all tracks in library order.
func (l *Library) Tracks() []Track {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]Track, len(l.items))
	for i, it := range l.items {
		out[i] = it.Track
	}
	return out
}

// Len returns the number of tracks.
func (l *Library) Len() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.items)
}

// Get looks a track up by ID.
func (l *Library) Get(id string) (Track, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	i, ok := l.index[id]
	if !ok {
		return Track{}, false
	}
	return l.items[i].Track, true
}

// First returns the first track in library order.
func (l *Library) First() (Track, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.items) == 0 {
		return Track{}, false
	}
	return l.items[0].Track, true
}

// Neighbor returns the track delta positions away from id, wrapping around.
func (l *Library) Neighbor(id string, delta int) (Track, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	n := len(l.items)
	if n == 0 {
		return Track{}, false
	}
	i, ok := l.index[id]
	if !ok {
		return Track{}, false
	}
	j := ((i+delta)%n + n) % n
	return l.items[j].Track, true
}

// SetDuration records a track's duration once a client has learned it.
func (l *Library) SetDuration(id string, seconds float64) {
	if seconds <= 0 || seconds != seconds { // NaN guard
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if i, ok := l.index[id]; ok && l.items[i].Track.Duration == 0 {
		l.items[i].Track.Duration = seconds
	}
}

func (l *Library) lookup(id string) (Item, Provider, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	i, ok := l.index[id]
	if !ok {
		return Item{}, nil, ErrNotFound
	}
	return l.items[i], l.owner[i], nil
}

// OpenAudio opens a track's audio stream. The caller must call Audio.Close.
func (l *Library) OpenAudio(id string) (Audio, error) {
	it, p, err := l.lookup(id)
	if err != nil {
		return Audio{}, err
	}
	return p.OpenAudio(it)
}

// Cover returns cover art for a track. When size > 0 and the image is a
// raster format, it is downscaled so that its longest side is at most size
// pixels (results are cached).
func (l *Library) Cover(id string, size int) ([]byte, string, error) {
	it, p, err := l.lookup(id)
	if err != nil {
		return nil, "", err
	}
	if size <= 0 {
		return p.Cover(it)
	}
	key := fmt.Sprintf("%s@%d", id, size)
	if data, ok := l.thumbs.get(key); ok {
		return data, thumbMIME(data), nil
	}
	raw, mime, err := p.Cover(it)
	if err != nil {
		return nil, "", err
	}
	data, outMIME, terr := Thumbnail(raw, mime, size)
	if terr != nil { // undecodable (e.g. WebP): serve the original
		return raw, mime, nil
	}
	if outMIME == "image/jpeg" {
		l.thumbs.put(key, data)
	}
	return data, outMIME, nil
}

type thumbCache struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (c *thumbCache) get(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	return v, ok
}

func (c *thumbCache) put(k string, v []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) > 2048 { // crude bound; thumbnails are small
		c.m = map[string][]byte{}
	}
	c.m[k] = v
}

func (c *thumbCache) reset() {
	c.mu.Lock()
	c.m = map[string][]byte{}
	c.mu.Unlock()
}

func thumbMIME(b []byte) string {
	if len(b) > 2 && b[0] == 0xFF && b[1] == 0xD8 {
		return "image/jpeg"
	}
	return "application/octet-stream"
}
