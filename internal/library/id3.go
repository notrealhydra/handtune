package library

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"unicode/utf16"
)

// ID3 holds the metadata HandTune cares about from an ID3v2 tag.
type ID3 struct {
	Title, Artist, Album string
	Cover                []byte
	CoverMIME            string
}

const maxID3Size = 32 << 20

// ReadID3 parses an ID3v2.2/2.3/2.4 tag at the start of r. Cover art is only
// extracted when wantCover is true. If r has no tag, a zero ID3 and
// errNoTag are returned.
func ReadID3(r io.Reader, wantCover bool) (ID3, error) {
	var out ID3
	var h [10]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return out, errNoTag
	}
	if string(h[:3]) != "ID3" {
		return out, errNoTag
	}
	ver := int(h[3])
	if ver < 2 || ver > 4 {
		return out, errors.New("id3: unsupported version")
	}
	flags := h[5]
	size := syncsafe(h[6:10])
	if size <= 0 || size > maxID3Size {
		return out, errors.New("id3: bad tag size")
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return out, err
	}
	if flags&0x80 != 0 { // tag-level unsynchronisation
		body = bytes.ReplaceAll(body, []byte{0xFF, 0x00}, []byte{0xFF})
	}
	pos := 0
	if flags&0x40 != 0 && ver >= 3 && len(body) >= 4 { // extended header
		var n int
		if ver == 4 {
			n = syncsafe(body[:4])
		} else {
			n = int(binary.BigEndian.Uint32(body[:4])) + 4
		}
		if n > 0 && n <= len(body) {
			pos = n
		}
	}

	idLen, hdrLen := 4, 10
	if ver == 2 {
		idLen, hdrLen = 3, 6
	}
	bestCoverType := 255
	for pos+hdrLen <= len(body) {
		id := string(body[pos : pos+idLen])
		if id[0] == 0 { // padding
			break
		}
		var fsize int
		var fflags uint16
		switch ver {
		case 2:
			fsize = int(body[pos+3])<<16 | int(body[pos+4])<<8 | int(body[pos+5])
		case 3:
			fsize = int(binary.BigEndian.Uint32(body[pos+4 : pos+8]))
			fflags = binary.BigEndian.Uint16(body[pos+8 : pos+10])
		case 4:
			fsize = syncsafe(body[pos+4 : pos+8])
			fflags = binary.BigEndian.Uint16(body[pos+8 : pos+10])
		}
		start := pos + hdrLen
		end := start + fsize
		if fsize < 0 || end > len(body) {
			break
		}
		pos = end
		data := body[start:end]

		// Skip compressed / encrypted frames; undo per-frame bits we can.
		switch ver {
		case 3:
			if fflags&0x00C0 != 0 { // compression | encryption
				continue
			}
		case 4:
			if fflags&0x000C != 0 { // compression | encryption
				continue
			}
			if fflags&0x0001 != 0 && len(data) >= 4 { // data length indicator
				data = data[4:]
			}
			if fflags&0x0002 != 0 { // per-frame unsynchronisation
				data = bytes.ReplaceAll(data, []byte{0xFF, 0x00}, []byte{0xFF})
			}
		}

		switch id {
		case "TIT2", "TT2":
			out.Title = frameText(data)
		case "TPE1", "TP1":
			out.Artist = frameText(data)
		case "TALB", "TAL":
			out.Album = frameText(data)
		case "APIC", "PIC":
			if !wantCover {
				continue
			}
			mime, ptype, img := parsePicture(data, ver == 2)
			// Prefer picture type 3 (front cover), otherwise the first picture.
			if len(img) > 0 && (len(out.Cover) == 0 || (ptype == 3 && bestCoverType != 3)) {
				out.Cover, out.CoverMIME, bestCoverType = img, mime, ptype
			}
		}
	}
	return out, nil
}

var errNoTag = errors.New("id3: no tag")

// IsNoTag reports whether err means "file has no ID3v2 tag".
func IsNoTag(err error) bool { return err == errNoTag }

func syncsafe(b []byte) int {
	return int(b[0]&0x7F)<<21 | int(b[1]&0x7F)<<14 | int(b[2]&0x7F)<<7 | int(b[3]&0x7F)
}

func frameText(data []byte) string {
	if len(data) < 1 {
		return ""
	}
	s := decodeText(data[0], data[1:])
	// Multi-value frames are NUL separated; keep the first value.
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func decodeText(enc byte, b []byte) string {
	switch enc {
	case 0: // ISO-8859-1
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		return string(r)
	case 1, 2: // UTF-16 (with BOM) / UTF-16BE
		var order binary.ByteOrder = binary.BigEndian
		if enc == 1 && len(b) >= 2 {
			switch {
			case b[0] == 0xFF && b[1] == 0xFE:
				order, b = binary.LittleEndian, b[2:]
			case b[0] == 0xFE && b[1] == 0xFF:
				b = b[2:]
			}
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = order.Uint16(b[i*2:])
		}
		return string(utf16.Decode(u))
	default: // 3: UTF-8
		return string(b)
	}
}

// parsePicture decodes an APIC (v2.3/2.4) or PIC (v2.2) frame body.
func parsePicture(d []byte, v22 bool) (mime string, ptype int, img []byte) {
	if len(d) < 5 {
		return "", 255, nil
	}
	enc := d[0]
	p := 1
	if v22 {
		switch strings.ToUpper(string(d[p : p+3])) {
		case "PNG":
			mime = "image/png"
		default:
			mime = "image/jpeg"
		}
		p += 3
	} else {
		i := bytes.IndexByte(d[p:], 0)
		if i < 0 {
			return "", 255, nil
		}
		mime = strings.ToLower(string(d[p : p+i]))
		p += i + 1
		if mime == "image/jpg" || mime == "jpg" || mime == "" {
			mime = "image/jpeg"
		}
	}
	if p >= len(d) {
		return "", 255, nil
	}
	ptype = int(d[p])
	p++
	// Skip the description, whose terminator depends on the text encoding.
	if enc == 1 || enc == 2 {
		for p+1 < len(d) && !(d[p] == 0 && d[p+1] == 0) {
			p += 2
		}
		p += 2
	} else {
		i := bytes.IndexByte(d[min(p, len(d)):], 0)
		if i < 0 {
			return "", 255, nil
		}
		p += i + 1
	}
	if p >= len(d) {
		return "", 255, nil
	}
	img = d[p:]
	// Sniff: some taggers write the wrong MIME type.
	switch {
	case bytes.HasPrefix(img, []byte{0xFF, 0xD8}):
		mime = "image/jpeg"
	case bytes.HasPrefix(img, []byte("\x89PNG")):
		mime = "image/png"
	}
	return mime, ptype, img
}
