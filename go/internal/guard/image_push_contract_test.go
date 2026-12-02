package guard

import (
	"encoding/binary"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// These are explicit outcomes from the retired Python ImageBlobTests. Every
// case commits an actual blob and scans the published range, not just a parser.
func TestImagePushContracts(t *testing.T) {
	ptHermeticGit(t)
	term := "zebra" + "corp"
	raw := []byte(term)
	imagePNG := func(chunks ...[]byte) []byte {
		out := append([]byte{}, pngMagic...)
		out = append(out, pngChunk("IHDR", []byte{0, 0, 0, 1, 0, 0, 0, 1, 8, 0, 0, 0, 0})...)
		for _, chunk := range chunks {
			out = append(out, chunk...)
		}
		return append(out, pngChunk("IEND", nil)...)
	}
	clean := imagePNG(pngChunk("IDAT", []byte("x")))
	badCRC := imagePNG(pngChunk("IDAT", raw))
	at := strings.Index(string(badCRC), "IDAT") + 4 + len(raw)
	badCRC[at] ^= 0xff
	gif := func(label byte) []byte {
		b := append([]byte("GIF89a"), 1, 0, 1, 0, 0, 0, 0)
		b = append(b, 0x21, label, byte(len(raw)))
		b = append(b, raw...)
		return append(b, 0, 0x3b)
	}
	jpg := func(label byte) []byte {
		b := []byte{0xff, 0xd8, 0xff, label}
		b = binary.BigEndian.AppendUint16(b, uint16(2+len(raw)))
		b = append(b, raw...)
		return append(b, 0xff, 0xda, 0, 2, 0xff, 0xd9)
	}
	webp := func(kind string, data []byte) []byte {
		chunk := binary.LittleEndian.AppendUint32([]byte(kind), uint32(len(data)))
		chunk = append(chunk, data...)
		if len(data)%2 != 0 {
			chunk = append(chunk, 0)
		}
		b := binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(4+len(chunk)))
		return append(append(b, []byte("WEBP")...), chunk...)
	}
	pixelsJPG := append([]byte{0xff, 0xd8, 0xff, 0xe0, 0, 4, 'a', 'b', 0xff, 0xda, 0, 4, 'c', 'd'}, raw...)
	pixelsJPG = append(pixelsJPG, 0xff, 0xd9)
	lateJPG := []byte{0xff, 0xd8, 0xff, 0xda, 0, 2, 'a', 'b', 0xff, 0}
	lateJPG = append(lateJPG, jpg(0xfe)[2:]...)
	cases := []struct {
		name                   string
		data                   []byte
		part                   string
		message, author, notes string
	}{
		{name: "pixels.png", data: imagePNG(pngChunk("IDAT", append([]byte{0}, raw...)))},
		{name: "text.png", data: imagePNG(pngChunk("tEXt", append([]byte("Comment\x00"), raw...))), part: "text.png:tEXt"},
		{name: "compressed.png", data: imagePNG(pngChunk("zTXt", append([]byte("Comment\x00\x00"), zlibBytes(term)...))), part: "compressed.png:zTXt"},
		{name: "fake.png", data: append(raw, '\n'), part: "fake.png:1"},
		{name: "blob.bin", data: append(append([]byte{0, 1, 2}, raw...), 0xff), part: "blob.bin"},
		{name: "unknown.png", data: imagePNG(pngChunk("prVt", []byte("x")), pngChunk("IDAT", raw)), part: "unknown.png"},
		{name: "trailing.png", data: append(append([]byte{}, clean...), raw...), part: "trailing.png"},
		{name: "crc.png", data: badCRC, part: "crc.png"},
		{name: "message.png", data: clean, part: ":message", message: "about " + term},
		{name: term + ".png", data: clean, part: ":path"},
		{name: "author.png", data: clean, part: ":author", author: term},
		{name: "alongside.png", data: clean, part: "notes.txt:1", notes: term + "\n"},
		{name: "comment.gif", data: gif(0xfe), part: "comment.gif:extension"},
		{name: "pixels.jpg", data: pixelsJPG},
		{name: "comment.jpg", data: jpg(0xfe), part: "comment.jpg:segment fe"},
		{name: "pixels.webp", data: webp("VP8 ", raw)},
		{name: "exif.webp", data: webp("EXIF", raw), part: "exif.webp:EXIF"},
		{name: "palette.png", data: imagePNG(pngChunk("sPLT", append([]byte("pal\x00\x08"), raw...))), part: "palette.png:sPLT"},
		{name: "itxt.png", data: imagePNG(pngChunk("iTXt", append([]byte("Comment\x00\x01\x00\x00\x00"), zlibBytes(term)...))), part: "itxt.png:iTXt"},
		{name: "exif.png", data: imagePNG(pngChunk("eXIf", append([]byte("II*\x00"), raw...))), part: "exif.png:eXIf"},
		{name: "bad.png", data: imagePNG(pngChunk("zTXt", append([]byte("k\x00\x00notzlib"), raw...))), part: "bad.png"},
		{name: "control.gif", data: gif(0xf9), part: "control.gif:extension"},
		{name: "late.jpg", data: lateJPG, part: "late.jpg:segment fe"},
		{name: "app1.jpg", data: jpg(0xe1), part: "app1.jpg:segment e1"},
		{name: "icc.webp", data: webp("ICCP", raw), part: "icc.webp:ICCP"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprintf("%02d-%s", i, c.name), func(t *testing.T) {
			dir := t.TempDir()
			runGit(t, dir, "init", "-q", "-b", "main")
			runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
			base := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
			putFile(t, filepath.Join(dir, c.name), c.data)
			if c.notes != "" {
				putFile(t, filepath.Join(dir, "notes.txt"), []byte(c.notes))
			}
			runGit(t, dir, "add", "-A")
			if c.author != "" {
				t.Setenv("GIT_AUTHOR_NAME", c.author)
			}
			msg := c.message
			if msg == "" {
				msg = "add image"
			}
			runGit(t, dir, "commit", "-q", "-m", msg)
			hits, err := ciCheckPush(dir, base, "HEAD", newCIScanner([]string{term}, true), nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.part == "" {
				if len(hits) != 0 {
					t.Fatalf("pixels scanned: %v", hits)
				}
				return
			}
			found := false
			for _, h := range hits {
				if h.id == "owner-term" && strings.Contains(h.loc, c.part) {
					found = true
				}
				if strings.Contains(h.loc, term) || strings.Contains(h.masked, term) {
					t.Fatalf("unmasked finding: %v", h)
				}
				if c.notes != "" && strings.Contains(h.loc, c.name) {
					t.Fatalf("clean image flagged: %v", h)
				}
			}
			if !found {
				t.Fatalf("missing %s finding: %v", c.part, hits)
			}
		})
	}
}
