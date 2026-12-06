// Package player holds HandTune's authoritative playback state: which track
// is current, whether it is playing, the volume, and the queue order. It does
// not produce sound itself; connected UIs render audio and report progress.
package player

import (
	"errors"
	"math"
	"sync"

	"github.com/sshcomet/handtune/internal/library"
)

// ErrNoTracks is returned when a command needs a track but the library is empty.
var ErrNoTracks = errors.New("player: library is empty")

// ErrUnknownTrack is returned when a track ID does not exist.
var ErrUnknownTrack = errors.New("player: unknown track")

// Catalog is the part of library.Library the player depends on.
type Catalog interface {
	Get(id string) (library.Track, bool)
	First() (library.Track, bool)
	Neighbor(id string, delta int) (library.Track, bool)
	SetDuration(id string, seconds float64)
}

// State is a snapshot of playback, sent to every client on change.
type State struct {
	TrackID  string  `json:"trackId"`
	Playing  bool    `json:"playing"`
	Position float64 `json:"position"` // seconds, last reported by a client
	Duration float64 `json:"duration"` // seconds, 0 if unknown
	Volume   float64 `json:"volume"`   // 0..1
	// Rev increases on every broadcast change. SeekRev increases whenever
	// clients must jump to Position (new track or explicit seek).
	Rev     uint64 `json:"rev"`
	SeekRev uint64 `json:"seekRev"`
}

// Player is safe for concurrent use.
type Player struct {
	cat Catalog

	mu        sync.Mutex
	st        State
	listeners []func(State)
}

// New creates a stopped player at 80% volume.
func New(c Catalog) *Player {
	return &Player{cat: c, st: State{Volume: 0.8}}
}

// OnChange registers fn to be called (outside any lock) after each change that
// clients should hear about. Progress reports do not trigger it.
func (p *Player) OnChange(fn func(State)) {
	p.mu.Lock()
	p.listeners = append(p.listeners, fn)
	p.mu.Unlock()
}

// State returns the current snapshot.
func (p *Player) State() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.st
}

// commit finalises a mutation made while holding p.mu and notifies listeners.
// It unlocks p.mu.
func (p *Player) commit(seek bool) State {
	p.st.Rev++
	if seek {
		p.st.SeekRev++
	}
	st := p.st
	ls := append([]func(State){}, p.listeners...)
	p.mu.Unlock()
	for _, fn := range ls {
		fn(st)
	}
	return st
}

// Play starts the track with the given ID from the beginning.
func (p *Player) Play(id string) (State, error) {
	t, ok := p.cat.Get(id)
	if !ok {
		return p.State(), ErrUnknownTrack
	}
	p.mu.Lock()
	p.st.TrackID, p.st.Playing = t.ID, true
	p.st.Position, p.st.Duration = 0, t.Duration
	return p.commit(true), nil
}

// Pause pauses playback.
func (p *Player) Pause() State {
	p.mu.Lock()
	if !p.st.Playing {
		defer p.mu.Unlock()
		return p.st
	}
	p.st.Playing = false
	return p.commit(false)
}

// Resume continues playback, starting the first track if nothing is loaded.
func (p *Player) Resume() (State, error) {
	p.mu.Lock()
	if p.st.TrackID == "" {
		p.mu.Unlock()
		t, ok := p.cat.First()
		if !ok {
			return p.State(), ErrNoTracks
		}
		return p.Play(t.ID)
	}
	if p.st.Playing {
		defer p.mu.Unlock()
		return p.st, nil
	}
	p.st.Playing = true
	return p.commit(false), nil
}

// Toggle flips between playing and paused.
func (p *Player) Toggle() (State, error) {
	if p.State().Playing {
		return p.Pause(), nil
	}
	return p.Resume()
}

// Next skips to the following track in library order (wrapping).
func (p *Player) Next() (State, error) { return p.step(1) }

// Prev skips to the previous track (wrapping). If more than 3 seconds of the
// current track have been played it restarts the track instead, like most players.
func (p *Player) Prev() (State, error) {
	st := p.State()
	if st.TrackID != "" && st.Position > 3 {
		return p.Seek(0), nil
	}
	return p.step(-1)
}

func (p *Player) step(delta int) (State, error) {
	cur := p.State().TrackID
	var (
		t  library.Track
		ok bool
	)
	if cur == "" {
		t, ok = p.cat.First()
	} else if t, ok = p.cat.Neighbor(cur, delta); !ok {
		t, ok = p.cat.First() // current track vanished after a rescan
	}
	if !ok {
		return p.State(), ErrNoTracks
	}
	return p.Play(t.ID)
}

// Seek jumps to an absolute position in seconds.
func (p *Player) Seek(pos float64) State {
	p.mu.Lock()
	if math.IsNaN(pos) || pos < 0 {
		pos = 0
	}
	if d := p.st.Duration; d > 0 && pos > d {
		pos = d
	}
	p.st.Position = pos
	return p.commit(true)
}

// SetVolume sets the volume, clamped to 0..1.
func (p *Player) SetVolume(v float64) State {
	p.mu.Lock()
	p.st.Volume = clamp01(v)
	return p.commit(false)
}

// AdjustVolume changes the volume by delta (e.g. +0.1).
func (p *Player) AdjustVolume(delta float64) State {
	p.mu.Lock()
	p.st.Volume = clamp01(p.st.Volume + delta)
	return p.commit(false)
}

// Ended is called by a client when a track finishes. It advances the queue,
// but only if trackID is still current, so several open UIs do not skip
// multiple tracks.
func (p *Player) Ended(trackID string) (State, error) {
	st := p.State()
	if st.TrackID != trackID || !st.Playing {
		return st, nil
	}
	return p.Next()
}

// Progress records the position and duration reported by the audio-playing
// client. It deliberately does not notify listeners.
func (p *Player) Progress(trackID string, pos, dur float64) {
	if math.IsNaN(pos) || math.IsNaN(dur) || pos < 0 || dur < 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if trackID != p.st.TrackID {
		return
	}
	p.st.Position = pos
	if dur > 0 {
		p.st.Duration = dur
		p.cat.SetDuration(trackID, dur)
	}
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(0, math.Min(1, v))
}
