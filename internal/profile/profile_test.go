package profile

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestLastMonths(t *testing.T) {
	m := lastMonths(time.Date(2026, 2, 28, 23, 0, 0, 0, time.UTC))
	if len(m) != months || monthOf(m[0].Start) != 202509 || monthOf(m[months-1].Start) != 202602 {
		t.Errorf("got %v", m)
	}
}

func TestLinks(t *testing.T) {
	for in, want := range map[string]string{
		" example.com\n\nhttp://a.b/c?d=1 ": "https://example.com\nhttp://a.b/c?d=1",
		"":                                  "",
		"javascript:alert(1)":               "!",
		"javascript://a.b/%0aalert(1)":      "!",
		"https://user:pass@a.b":             "!",
		"https://localhost":                 "!",
		"a.b c.d":                           "!",
		"data:text/html,x":                  "!",
		"a.b\nc.d\ne.f\ng.h\ni.j":           "!",
		"https://a.b/" + strings.Repeat("x", 200): "!",
	} {
		got, err := cleanLinks(strings.Split(in, "\n"))
		if err != nil {
			got = "!"
		}
		if got != want {
			t.Errorf("%q: got %q %v, want %q", in, got, err, want)
		}
	}
}

func TestMostUsed(t *testing.T) {
	for want, in := range map[string]string{
		"Go": "A\x00a.go\x00A\x00b.go\x00A\x00c.js\x00", "": "A\x00README\x00",
		"Rust": "A\x00vendor/a.go\x00A\x00x/node_modules/b.js\x00A\x00src/m.RS",
	} {
		if got := mostUsed(strings.Split(in, "\x00")); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// exif wraps a JPEG with an orientation, as a camera does.
func exif(t *testing.T, img image.Image, turn uint16) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	tiff := []byte("Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00")
	binary.BigEndian.PutUint16(tiff[24:], turn)
	seg := binary.BigEndian.AppendUint16([]byte{0xff, 0xe1}, uint16(len(tiff)+2))
	return append(append(append([]byte{}, b.Bytes()[:2]...), append(seg, tiff...)...), b.Bytes()[2:]...)
}

func TestShrink(t *testing.T) {
	// Red on top, blue below, wider than high.
	img := image.NewRGBA(image.Rect(0, 0, 600, 400))
	for y := range 400 {
		for x := range 600 {
			c := color.RGBA{255, 0, 0, 255}
			if y >= 200 {
				c = color.RGBA{0, 0, 255, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	for turn, red := range map[uint16][2]int{1: {128, 20}, 3: {128, 236}, 6: {236, 128}, 8: {20, 128}} {
		p, err := shrink(exif(t, img, turn))
		if err != nil || p.Type != "image/jpeg" || bytes.Contains(p.Data, []byte("Exif")) {
			t.Fatalf("turn %d: %v %s", turn, err, p.Type)
		}
		out, _, err := image.Decode(bytes.NewReader(p.Data))
		if err != nil || out.Bounds().Dx() != avatarSize || out.Bounds().Dy() != avatarSize {
			t.Fatalf("turn %d: %v %v", turn, err, out.Bounds())
		}
		if r, _, b, _ := out.At(red[0], red[1]).RGBA(); r>>8 < 200 || b>>8 > 60 {
			t.Errorf("turn %d: not red at %v", turn, red)
		}
	}
	clear := image.NewNRGBA(image.Rect(0, 0, 3, 3))
	var b bytes.Buffer
	png.Encode(&b, clear)
	if p, err := shrink(b.Bytes()); err != nil || p.Type != "image/png" {
		t.Errorf("see-through: %v %s", err, p.Type)
	}
}

func TestShrinkHostile(t *testing.T) {
	var b bytes.Buffer
	png.Encode(&b, image.NewGray(image.Rect(0, 0, 2, 2)))
	bomb := bytes.Clone(b.Bytes())
	binary.BigEndian.PutUint32(bomb[16:], 60000)
	binary.BigEndian.PutUint32(bomb[20:], 60000)
	for name, d := range map[string][]byte{
		"empty": nil, "svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"huge size": bomb, "cut short": b.Bytes()[:40], "too long": make([]byte, MaxPicture+1),
	} {
		if _, err := shrink(d); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func FuzzOrientation(f *testing.F) {
	f.Add(exif(&testing.T{}, image.NewGray(image.Rect(0, 0, 1, 1)), 6))
	f.Fuzz(func(t *testing.T, d []byte) {
		if v := orientation(d); v < 1 || v > 8 {
			t.Errorf("got %d", v)
		}
	})
}
