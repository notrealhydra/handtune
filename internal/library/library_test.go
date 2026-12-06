package library

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// ---- ID3 helpers ---------------------------------------------------------

func syncsafeBytes(n int) []byte {
	return []byte{byte(n >> 21 & 0x7F), byte(n >> 14 & 0x7F), byte(n >> 7 & 0x7F), byte(n & 0x7F)}
}

func frame23(id string, body []byte) []byte {
	var b bytes.Buffer
	b.WriteString(id)
	_ = binary.Write(&b, binary.BigEndian, uint32(len(body)))
	b.Write([]byte{0, 0})
	b.Write(body)
	return b.Bytes()
}

func frame24(id string, body []byte) []byte {
	var b bytes.Buffer
	b.WriteString(id)
	b.Write(syncsafeBytes(len(body)))
	b.Write([]byte{0, 0})
	b.Write(body)
	return b.Bytes()
}

func tag(ver byte, frames ...[]byte) []byte {
	body := bytes.Join(frames, nil)
	body = append(body, make([]byte, 20)...) // padding
	out := []byte{'I', 'D', '3', ver, 0, 0}
	out = append(out, syncsafeBytes(len(body))...)
	return append(out, body...)
}

func latin(s string) []byte { return append([]byte{0}, s...) }
func utf8f(s string) []byte { return append([]byte{3}, s...) }
func utf16f(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := []byte{1, 0xFF, 0xFE}
	for _, c := range u {
		out = append(out, byte(c), byte(c>>8))
	}
	return out
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestID3v23Text(t *testing.T) {
	data := tag(3,
		frame23("TIT2", latin("Sparkle")),
		frame23("TPE1", utf16f("Tatsuro Yamashita")),
		frame23("TALB", utf8f("For You")),
	)
	got, err := ReadID3(bytes.NewReader(data), false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Sparkle" || got.Artist != "Tatsuro Yamashita" || got.Album != "For You" {
		t.Fatalf("got %+v", got)
	}
}

func TestID3v24AndCover(t *testing.T) {
	img := pngBytes(t, 8, 8)
	apic := append([]byte{0}, []byte("image/png\x00")...)
	apic = append(apic, 3, 0) // front cover, empty description
	apic = append(apic, img...)
	other := append([]byte{0}, []byte("image/png\x00")...)
	other = append(other, 0, 0)
	other = append(other, []byte("not-the-front")...)

	data := tag(4, frame24("APIC", other), frame24("TIT2", utf8f("Title")), frame24("APIC", apic))
	noCover, err := ReadID3(bytes.NewReader(data), false)
	if err != nil || noCover.Title != "Title" || len(noCover.Cover) != 0 {
		t.Fatalf("wantCover=false: %+v %v", noCover, err)
	}
	withCover, err := ReadID3(bytes.NewReader(data), true)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(withCover.Cover, img) || withCover.CoverMIME != "image/png" {
		t.Fatalf("front cover not preferred: mime=%q len=%d", withCover.CoverMIME, len(withCover.Cover))
	}
}

func TestID3NoTag(t *testing.T) {
	_, err := ReadID3(strings.NewReader("this is not an mp3 with a tag"), false)
	if !IsNoTag(err) {
		t.Fatalf("want no-tag error, got %v", err)
	}
}

func TestID3Truncated(t *testing.T) {
	data := tag(3, frame23("TIT2", latin("Hello")))
	if _, err := ReadID3(bytes.NewReader(data[:14]), false); err == nil {
		t.Fatal("expected error for truncated tag")
	}
}

// ---- Local provider ------------------------------------------------------

func TestLocalScan(t *testing.T) {
	dir := t.TempDir()
	album := filepath.Join(dir, "Some Album")
	_ = os.MkdirAll(album, 0o755)
	_ = os.MkdirAll(filepath.Join(dir, ".hidden"), 0o755)

	tagged := append(tag(3, frame23("TIT2", utf8f("Tagged Title")), frame23("TPE1", utf8f("Tagged Artist"))), make([]byte, 64)...)
	mustWrite(t, filepath.Join(album, "01 - whatever.mp3"), tagged)
	mustWrite(t, filepath.Join(album, "Plain Artist - Plain Song.flac"), []byte("fLaC"))
	mustWrite(t, filepath.Join(dir, ".hidden", "skip.mp3"), []byte("x"))
	mustWrite(t, filepath.Join(dir, "notes.txt"), []byte("x"))
	mustWrite(t, filepath.Join(album, "cover.png"), pngBytes(t, 4, 4))

	lib := New(&Local{Root: dir})
	if err := lib.Rescan(context.Background()); err != nil {
		t.Fatal(err)
	}
	tracks := lib.Tracks()
	if len(tracks) != 2 {
		t.Fatalf("want 2 tracks, got %d: %+v", len(tracks), tracks)
	}
	byTitle := map[string]Track{}
	for _, tr := range tracks {
		byTitle[tr.Title] = tr
	}
	a, ok := byTitle["Tagged Title"]
	if !ok || a.Artist != "Tagged Artist" || a.Album != "Some Album" {
		t.Fatalf("tagged track wrong: %+v", a)
	}
	b, ok := byTitle["Plain Song"]
	if !ok || b.Artist != "Plain Artist" {
		t.Fatalf("filename-parsed track wrong: %+v", b)
	}

	// cover.png next to the files is picked up and thumbnailed.
	data, mime, err := lib.Cover(b.ID, 0)
	if err != nil || mime != "image/png" || len(data) == 0 {
		t.Fatalf("cover: mime=%q err=%v", mime, err)
	}

	au, err := lib.OpenAudio(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer au.Close()
	if au.MIME != "audio/flac" {
		t.Fatalf("mime %q", au.MIME)
	}
	if _, err := lib.OpenAudio("nope"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLocalMissingRoot(t *testing.T) {
	lib := New(&Local{Root: filepath.Join(t.TempDir(), "nope")})
	if err := lib.Rescan(context.Background()); err == nil {
		t.Fatal("expected error for missing directory")
	}
	if lib.Len() != 0 {
		t.Fatal("library should be empty")
	}
}

// ---- Demo provider -------------------------------------------------------

func TestDemoLibrary(t *testing.T) {
	lib := New(&Demo{})
	if err := lib.Rescan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lib.Len() != 40 {
		t.Fatalf("want 40 demo tracks, got %d", lib.Len())
	}
	seen := map[string]bool{}
	for _, tr := range lib.Tracks() {
		if seen[tr.ID] {
			t.Fatalf("duplicate id %s", tr.ID)
		}
		seen[tr.ID] = true
		if tr.Title == "" || tr.Artist == "" {
			t.Fatalf("incomplete track %+v", tr)
		}
	}

	first, _ := lib.First()
	svg, mime, err := lib.Cover(first.ID, 128)
	if err != nil || mime != "image/svg+xml" || !bytes.HasPrefix(svg, []byte("<svg")) {
		t.Fatalf("cover: %q %v", mime, err)
	}
	// Deterministic.
	svg2, _, _ := lib.Cover(first.ID, 128)
	if !bytes.Equal(svg, svg2) {
		t.Fatal("cover art is not deterministic")
	}
}

func TestDemoAudioIsValidWAV(t *testing.T) {
	d := &Demo{}
	items, _ := d.Scan(context.Background())
	au, err := d.OpenAudio(items[3])
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(au.Content)
	if len(data) < 44 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		t.Fatal("not a WAV file")
	}
	dataLen := binary.LittleEndian.Uint32(data[40:44])
	if int(dataLen) != len(data)-44 {
		t.Fatalf("data chunk length %d != %d", dataLen, len(data)-44)
	}
	// Not silent, not clipped to garbage.
	var peak int16
	for i := 44; i+1 < len(data); i += 2 {
		v := int16(binary.LittleEndian.Uint16(data[i:]))
		if v < 0 {
			v = -v
		}
		if v > peak {
			peak = v
		}
	}
	if peak < 2000 {
		t.Fatalf("audio is nearly silent (peak %d)", peak)
	}
	// Deterministic per track, different between tracks.
	au2, _ := d.OpenAudio(items[3])
	data2, _ := io.ReadAll(au2.Content)
	if !bytes.Equal(data, data2) {
		t.Fatal("same track rendered differently")
	}
	au3, _ := d.OpenAudio(items[4])
	data3, _ := io.ReadAll(au3.Content)
	if bytes.Equal(data, data3) {
		t.Fatal("different tracks sound identical")
	}
}

// ---- Library behaviour ---------------------------------------------------

func TestNeighborWraps(t *testing.T) {
	lib := New(&Demo{Count: 5})
	_ = lib.Rescan(context.Background())
	tracks := lib.Tracks()
	n, _ := lib.Neighbor(tracks[4].ID, 1)
	if n.ID != tracks[0].ID {
		t.Fatalf("next of last should wrap to first")
	}
	p, _ := lib.Neighbor(tracks[0].ID, -1)
	if p.ID != tracks[4].ID {
		t.Fatalf("prev of first should wrap to last")
	}
	if _, ok := lib.Neighbor("missing", 1); ok {
		t.Fatal("unknown id should not resolve")
	}
}

func TestSetDurationOnlyOnce(t *testing.T) {
	lib := New(&Local{Root: t.TempDir()})
	dir := lib.providers[0].(*Local).Root
	mustWrite(t, filepath.Join(dir, "A - B.mp3"), []byte("x"))
	_ = lib.Rescan(context.Background())
	tr := lib.Tracks()[0]
	lib.SetDuration(tr.ID, 123)
	lib.SetDuration(tr.ID, 5)
	lib.SetDuration(tr.ID, -1)
	got, _ := lib.Get(tr.ID)
	if got.Duration != 123 {
		t.Fatalf("duration %v", got.Duration)
	}
}

func TestThumbnail(t *testing.T) {
	src := pngBytes(t, 400, 200)
	out, mime, err := Thumbnail(src, "image/png", 100)
	if err != nil || mime != "image/jpeg" {
		t.Fatalf("%v %q", err, mime)
	}
	img, _, err := image.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 100 || b.Dy() != 50 {
		t.Fatalf("size %v", b)
	}
	// Small images are untouched; garbage errors out; SVG passes through.
	if o, _, _ := Thumbnail(pngBytes(t, 10, 10), "image/png", 100); len(o) == 0 {
		t.Fatal("small image lost")
	}
	if _, _, err := Thumbnail([]byte("junk"), "image/png", 100); err == nil {
		t.Fatal("expected decode error")
	}
	if o, m, _ := Thumbnail([]byte("<svg/>"), "image/svg+xml", 100); string(o) != "<svg/>" || m != "image/svg+xml" {
		t.Fatal("svg should pass through")
	}
}
