package library

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"html"
	"math"
	"math/rand"
	"strings"
	"sync"
	"time"
)

// Demo is a provider that fabricates a small catalogue: procedurally drawn
// cover art and short synthesized songs. It exists so HandTune can be tried
// without any music files and without shipping copyrighted material.
type Demo struct {
	Count int // number of tracks; defaults to 40

	mu    sync.Mutex
	audio map[string][]byte
}

var (
	demoAdj    = []string{"Neon", "Velvet", "Glass", "Paper", "Golden", "Midnight", "Quiet", "Electric"}
	demoNoun   = []string{"Tide", "Orchard", "Skyline", "Garden", "Static"}
	demoArtist = []string{
		"Aurelia Vale", "Northern Signal", "Pale Harbour", "Moss & Lantern", "Delta Bloom",
		"Marlow Quay", "Tidewater Choir", "Juno Arcade", "Fern Atlas", "Cobalt Parade",
		"Hollow Pines", "Mira Solano",
	}
)

func (d *Demo) Name() string { return "demo" }

func (d *Demo) Scan(ctx context.Context) ([]Item, error) {
	n := d.Count
	if n <= 0 {
		n = 40
	}
	items := make([]Item, 0, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("demo-%02d", i+1)
		title := demoAdj[i%len(demoAdj)] + " " + demoNoun[(i/len(demoAdj))%len(demoNoun)]
		if i >= len(demoAdj)*len(demoNoun) {
			title += fmt.Sprintf(" %d", i/(len(demoAdj)*len(demoNoun))+1)
		}
		items = append(items, Item{
			Ref: id,
			Track: Track{
				ID:        id,
				Title:     title,
				Artist:    demoArtist[(i*5+i/3)%len(demoArtist)],
				Album:     "Songs for the " + demoNoun[(i/len(demoAdj))%len(demoNoun)],
				Duration:  demoSeconds,
				StreamURL: "/api/tracks/" + id + "/stream",
				CoverURL:  "/api/tracks/" + id + "/cover",
			},
		})
	}
	return items, nil
}

func (d *Demo) OpenAudio(it Item) (Audio, error) {
	d.mu.Lock()
	if d.audio == nil {
		d.audio = map[string][]byte{}
	}
	data, ok := d.audio[it.Ref]
	d.mu.Unlock()
	if !ok {
		data = synthWAV(hashSeed(it.Ref), demoSeconds)
		d.mu.Lock()
		d.audio[it.Ref] = data
		d.mu.Unlock()
	}
	return Audio{
		Content: bytes.NewReader(data),
		Name:    it.Ref + ".wav",
		ModTime: time.Unix(0, 0),
		MIME:    "audio/wav",
		Close:   func() error { return nil },
	}, nil
}

func (d *Demo) Cover(it Item) ([]byte, string, error) {
	return CoverSVG(it.Track.ID, it.Track.Title, it.Track.Artist), "image/svg+xml", nil
}

func hashSeed(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// ---------------------------------------------------------------- cover art

// CoverSVG draws a deterministic abstract album cover for seed.
func CoverSVG(seed, title, artist string) []byte {
	r := rand.New(rand.NewSource(int64(hashSeed(seed))))
	h := r.Intn(360)
	hsl := func(dh, s, l int) string { return fmt.Sprintf("hsl(%d,%d%%,%d%%)", ((h+dh)%360+360)%360, s, l) }
	c1, c2, c3 := hsl(0, 70+r.Intn(20), 52+r.Intn(10)), hsl(30+r.Intn(60), 65+r.Intn(25), 40+r.Intn(15)), hsl(180+r.Intn(50), 60+r.Intn(30), 62+r.Intn(15))
	dark := hsl(15, 45, 12)
	rot := r.Intn(360)

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512" width="512" height="512">`)
	fmt.Fprintf(&b, `<defs><linearGradient id="g" gradientTransform="rotate(%d .5 .5)"><stop offset="0" stop-color="%s"/><stop offset="1" stop-color="%s"/></linearGradient></defs>`, rot, c1, c2)
	fmt.Fprintf(&b, `<rect width="512" height="512" fill="url(#g)"/>`)

	switch r.Intn(6) {
	case 0: // sun and bands
		fmt.Fprintf(&b, `<circle cx="256" cy="%d" r="%d" fill="%s"/>`, 200+r.Intn(40), 110+r.Intn(40), c3)
		for i := 0; i < 7; i++ {
			y := 300 + i*30
			fmt.Fprintf(&b, `<rect x="0" y="%d" width="512" height="%d" fill="%s"/>`, y, 6+i*3, dark)
		}
	case 1: // concentric rings
		cx, cy := 150+r.Intn(210), 150+r.Intn(210)
		for i := 8; i >= 1; i-- {
			col := c3
			if i%2 == 0 {
				col = dark
			}
			fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="%d" fill="%s" opacity=".85"/>`, cx, cy, i*34, col)
		}
	case 2: // triangles
		for i := 0; i < 9; i++ {
			x, y, s := r.Intn(512), r.Intn(512), 80+r.Intn(160)
			col := []string{c3, dark, c1, c2}[r.Intn(4)]
			fmt.Fprintf(&b, `<polygon points="%d,%d %d,%d %d,%d" fill="%s" opacity=".8"/>`, x, y-s/2, x-s/2, y+s/2, x+s/2, y+s/2, col)
		}
	case 3: // stripes
		w := 24 + r.Intn(30)
		for x := 0; x < 512; x += w * 2 {
			fmt.Fprintf(&b, `<rect x="%d" y="0" width="%d" height="512" fill="%s" opacity=".7"/>`, x, w, c3)
		}
		fmt.Fprintf(&b, `<circle cx="256" cy="256" r="120" fill="%s"/>`, dark)
	case 4: // overlapping discs
		for i := 0; i < 7; i++ {
			col := []string{c3, dark, c1, c2}[r.Intn(4)]
			fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="%d" fill="%s" opacity=".72"/>`, r.Intn(512), r.Intn(512), 60+r.Intn(130), col)
		}
	default: // dot grid
		for gy := 0; gy < 8; gy++ {
			for gx := 0; gx < 8; gx++ {
				rad := 8 + (gx*gy)%5*5
				fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="%d" fill="%s" opacity=".8"/>`, 32+gx*64, 32+gy*64, rad, c3)
			}
		}
	}
	// Small caption, like a record sleeve.
	fmt.Fprintf(&b, `<rect x="0" y="440" width="512" height="72" fill="%s" opacity=".55"/>`, dark)
	fmt.Fprintf(&b, `<text x="24" y="478" font-family="Georgia,serif" font-style="italic" font-size="28" fill="#fff">%s</text>`, html.EscapeString(truncate(title, 26)))
	fmt.Fprintf(&b, `<text x="24" y="502" font-family="Helvetica,Arial,sans-serif" font-size="15" letter-spacing="2" fill="#ffffffcc">%s</text>`, html.EscapeString(strings.ToUpper(truncate(artist, 34))))
	b.WriteString(`</svg>`)
	return []byte(b.String())
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// -------------------------------------------------------------- synthesis

const (
	sampleRate  = 22050
	demoSeconds = 45.0
)

func midiFreq(m float64) float64 { return 440 * math.Pow(2, (m-69)/12) }

// synthWAV renders a short, calm instrumental (pad + arpeggio + bass + echo)
// determined entirely by seed, and returns it as a 16-bit mono WAV file.
func synthWAV(seed uint64, seconds float64) []byte {
	r := rand.New(rand.NewSource(int64(seed)))
	n := int(seconds * sampleRate)
	buf := make([]float64, n)

	bpm := 70 + r.Intn(40)
	beat := 60.0 / float64(bpm)
	root := []int{45, 47, 48, 50, 52, 53, 55}[r.Intn(7)]
	minor := r.Intn(2) == 0
	scale := []int{0, 2, 4, 7, 9}
	third := 4
	if minor {
		scale, third = []int{0, 3, 5, 7, 10}, 3
	}
	progression := []int{0, scale[2], scale[1], scale[3]}
	r.Shuffle(len(progression), func(i, j int) { progression[i], progression[j] = progression[j], progression[i] })

	addNote := func(start, dur, freq, amp float64, shape func(t, dur float64) float64, harm []float64) {
		i0 := int(start * sampleRate)
		cnt := int(dur * sampleRate)
		for k := 0; k < cnt; k++ {
			i := i0 + k
			if i < 0 || i >= n {
				continue
			}
			t := float64(k) / sampleRate
			env := shape(t, dur)
			var s float64
			for h, hv := range harm {
				s += hv * math.Sin(2*math.Pi*freq*float64(h+1)*t)
			}
			buf[i] += amp * env * s
		}
	}
	pluck := func(t, dur float64) float64 {
		a := math.Min(1, t/0.004)
		return a * math.Exp(-t*5.5)
	}
	pad := func(t, dur float64) float64 {
		a := math.Min(1, t/0.5)
		rel := math.Min(1, (dur-t)/0.7)
		if rel < 0 {
			rel = 0
		}
		return a * rel
	}
	bass := func(t, dur float64) float64 {
		return math.Min(1, t/0.01) * math.Exp(-t*2.2)
	}

	bar := 4 * beat
	bars := int(seconds/bar) + 1
	for bi := 0; bi < bars; bi++ {
		t0 := float64(bi) * bar
		deg := progression[bi%len(progression)]
		base := root + 12 + deg
		for _, off := range []int{0, third, 7} {
			addNote(t0, bar+0.6, midiFreq(float64(base+off)), 0.07, pad, []float64{1, 0.35, 0.12})
		}
		addNote(t0, bar/2, midiFreq(float64(root+deg)), 0.22, bass, []float64{1, 0.4})
		addNote(t0+2*beat, bar/2, midiFreq(float64(root+deg)), 0.16, bass, []float64{1, 0.4})
		// Arpeggio on eighth notes.
		for e := 0; e < 8; e++ {
			if r.Intn(5) == 0 {
				continue // rest
			}
			note := root + 24 + deg + scale[r.Intn(len(scale))] + 12*r.Intn(2)
			addNote(t0+float64(e)*beat/2, 1.0, midiFreq(float64(note)), 0.10, pluck, []float64{1, 0.45, 0.2})
		}
	}

	// Feedback echo for space.
	d := int(beat * 0.75 * sampleRate)
	for i := d; i < n; i++ {
		buf[i] += 0.38 * buf[i-d]
	}

	// Normalise, fade in/out.
	peak := 1e-9
	for _, v := range buf {
		peak = math.Max(peak, math.Abs(v))
	}
	gain := 0.7 / peak
	fadeIn, fadeOut := int(0.4*sampleRate), int(2.5*sampleRate)
	pcm := make([]int16, n)
	for i, v := range buf {
		g := gain
		if i < fadeIn {
			g *= float64(i) / float64(fadeIn)
		}
		if rem := n - i; rem < fadeOut {
			g *= float64(rem) / float64(fadeOut)
		}
		pcm[i] = int16(math.Max(-1, math.Min(1, v*g)) * 32767)
	}

	var out bytes.Buffer
	dataLen := uint32(len(pcm) * 2)
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, 36+dataLen)
	out.WriteString("WAVEfmt ")
	_ = binary.Write(&out, binary.LittleEndian, uint32(16))
	_ = binary.Write(&out, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&out, binary.LittleEndian, uint16(1)) // mono
	_ = binary.Write(&out, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&out, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&out, binary.LittleEndian, uint16(2))
	_ = binary.Write(&out, binary.LittleEndian, uint16(16))
	out.WriteString("data")
	_ = binary.Write(&out, binary.LittleEndian, dataLen)
	_ = binary.Write(&out, binary.LittleEndian, pcm)
	return out.Bytes()
}
