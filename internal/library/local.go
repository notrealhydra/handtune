package library

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Local indexes audio files in a directory tree.
type Local struct {
	Root string
}

var audioExt = map[string]string{
	".mp3":  "audio/mpeg",
	".flac": "audio/flac",
	".ogg":  "audio/ogg",
	".oga":  "audio/ogg",
	".opus": "audio/ogg",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
	".wav":  "audio/wav",
}

var coverNames = []string{"cover", "folder", "front", "album", "albumart", "artwork"}
var coverExts = []string{".jpg", ".jpeg", ".png", ".webp", ".gif"}

func (l *Local) Name() string { return "local:" + l.Root }

func (l *Local) Scan(ctx context.Context) ([]Item, error) {
	root, err := filepath.Abs(l.Root)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(root); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return nil, errors.New("not a directory")
	}
	var items []Item
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable entries
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if _, ok := audioExt[ext]; !ok {
			return nil
		}
		items = append(items, Item{Track: l.describe(root, path, ext), Ref: path})
		return nil
	})
	return items, err
}

var leadingNumber = regexp.MustCompile(`^\s*\d{1,3}\s*[-._)]?\s+`)

func (l *Local) describe(root, path, ext string) Track {
	rel, _ := filepath.Rel(root, path)
	sum := sha1.Sum([]byte(filepath.ToSlash(rel)))
	id := hex.EncodeToString(sum[:6])

	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	base = strings.TrimSpace(leadingNumber.ReplaceAllString(base, ""))
	title, artist := base, ""
	if i := strings.Index(base, " - "); i > 0 {
		artist, title = strings.TrimSpace(base[:i]), strings.TrimSpace(base[i+3:])
	}
	album := ""
	if dir := filepath.Dir(path); dir != root {
		album = filepath.Base(dir)
	}

	if ext == ".mp3" {
		if f, err := os.Open(path); err == nil {
			if tag, err := ReadID3(f, false); err == nil {
				if tag.Title != "" {
					title = tag.Title
				}
				if tag.Artist != "" {
					artist = tag.Artist
				}
				if tag.Album != "" {
					album = tag.Album
				}
			}
			f.Close()
		}
	}
	if artist == "" {
		artist = "Unknown artist"
	}
	if title == "" {
		title = base
	}
	return Track{
		ID: id, Title: title, Artist: artist, Album: album,
		StreamURL: "/api/tracks/" + id + "/stream",
		CoverURL:  "/api/tracks/" + id + "/cover",
	}
}

func (l *Local) OpenAudio(it Item) (Audio, error) {
	f, err := os.Open(it.Ref)
	if err != nil {
		return Audio{}, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return Audio{}, err
	}
	ext := strings.ToLower(filepath.Ext(it.Ref))
	m := audioExt[ext]
	if m == "" {
		m = mime.TypeByExtension(ext)
	}
	return Audio{Content: f, Name: filepath.Base(it.Ref), ModTime: st.ModTime(), MIME: m, Close: f.Close}, nil
}

func (l *Local) Cover(it Item) ([]byte, string, error) {
	// 1. Embedded art (MP3).
	if strings.EqualFold(filepath.Ext(it.Ref), ".mp3") {
		if f, err := os.Open(it.Ref); err == nil {
			tag, err := ReadID3(f, true)
			f.Close()
			if err == nil && len(tag.Cover) > 0 {
				return tag.Cover, tag.CoverMIME, nil
			}
		}
	}
	// 2. Image next to the file: "<song>.jpg" or cover.jpg / folder.png ...
	dir := filepath.Dir(it.Ref)
	stem := strings.TrimSuffix(filepath.Base(it.Ref), filepath.Ext(it.Ref))
	candidates := []string{stem}
	candidates = append(candidates, coverNames...)
	for _, name := range candidates {
		for _, ext := range coverExts {
			if data, err := os.ReadFile(filepath.Join(dir, name+ext)); err == nil && len(data) > 0 {
				return data, mime.TypeByExtension(ext), nil
			}
			if data, err := os.ReadFile(filepath.Join(dir, strings.ToUpper(name[:1])+name[1:]+ext)); err == nil && len(data) > 0 {
				return data, mime.TypeByExtension(ext), nil
			}
		}
	}
	// 3. Generated placeholder so the grid is never empty.
	return CoverSVG(it.Track.ID, it.Track.Title, it.Track.Artist), "image/svg+xml", nil
}
