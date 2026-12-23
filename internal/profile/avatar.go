package profile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	_ "image/gif" // formats that image.Decode accepts
	"image/jpeg"
	"image/png"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

const (
	// MaxPicture is the largest file someone can upload.
	MaxPicture = 8 << 20
	maxPixels  = 16 << 20 // bounds the memory needed to decode
	avatarSize = 256
)

const errPicture = fail.Invalid("This picture could not be read. Use a PNG, JPEG or GIF file.")

type Picture struct {
	Type string
	Data []byte
}

func (s *Service) Avatar(ctx context.Context, hash string) (Picture, error) {
	a, err := s.db.Read().AvatarByHash(ctx, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return Picture{}, fail.ErrNotFound
	}
	return Picture{a.Type, a.Data}, err
}

// SetAvatar stores a new, small picture made from data. The file itself is
// never kept or served, so nothing hidden in it gets out: neither scripts nor
// the place where a photo was taken.
func (s *Service) SetAvatar(ctx context.Context, userID string, data []byte) error {
	p, err := s.Shrink(ctx, data)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(append([]byte(userID+"\x00"), p.Data...))
	hash := hex.EncodeToString(sum[:16])
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := q.SaveAvatar(ctx, dbq.SaveAvatarParams{UserID: userID, Hash: hash, Type: p.Type, Data: p.Data}); err != nil {
			return err
		}
		return q.SetUserAvatar(ctx, dbq.SetUserAvatarParams{Avatar: hash, ID: userID})
	})
}

// Shrink makes a small, square and clean picture from a file.
func (s *Service) Shrink(ctx context.Context, data []byte) (Picture, error) {
	select {
	case s.decoding <- struct{}{}:
		defer func() { <-s.decoding }()
	case <-ctx.Done():
		return Picture{}, fail.ErrBusy
	}
	return shrink(data)
}

func (s *Service) RemoveAvatar(ctx context.Context, userID string) error {
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		if err := q.DeleteAvatar(ctx, userID); err != nil {
			return err
		}
		return q.SetUserAvatar(ctx, dbq.SetUserAvatarParams{ID: userID})
	})
}

func shrink(data []byte) (Picture, error) {
	if len(data) > MaxPicture {
		return Picture{}, fail.Invalidf("A picture can be up to %d MB.", MaxPicture>>20)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return Picture{}, errPicture
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return Picture{}, fail.Invalid("This picture has too many pixels. Use one up to 16 megapixels.")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return Picture{}, errPicture
	}
	turn := 1
	if format == "jpeg" {
		turn = orientation(data)
	}
	small := square(img, turn)
	var out bytes.Buffer
	if small.Opaque() {
		err = jpeg.Encode(&out, small, &jpeg.Options{Quality: 88})
		return Picture{"image/jpeg", out.Bytes()}, err
	}
	err = png.Encode(&out, small)
	return Picture{"image/png", out.Bytes()}, err
}

// square cuts out the middle, scales it to avatarSize and turns it upright.
func square(img image.Image, turn int) *image.RGBA {
	const samples = 4 // in each direction, for each pixel
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	left, top := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	out := image.NewRGBA(image.Rect(0, 0, avatarSize, avatarSize))
	const steps = avatarSize * samples
	for y := range avatarSize {
		for x := range avatarSize {
			var sum [4]uint32
			for i := range samples * samples {
				sx, sy := x*samples+i%samples, y*samples+i/samples
				sx, sy = source(sx, sy, steps-1, turn)
				r, g, b, a := img.At(left+sx*side/steps, top+sy*side/steps).RGBA()
				for n, v := range [4]uint32{r, g, b, a} {
					sum[n] += v >> 8
				}
			}
			const n = samples * samples
			out.SetRGBA(x, y, color.RGBA{uint8(sum[0] / n), uint8(sum[1] / n), uint8(sum[2] / n), uint8(sum[3] / n)})
		}
	}
	return out
}

// source finds where an upright point is in a picture stored with the given
// EXIF orientation.
func source(x, y, last, turn int) (int, int) {
	switch turn {
	case 2:
		return last - x, y
	case 3:
		return last - x, last - y
	case 4:
		return x, last - y
	case 5:
		return y, x
	case 6:
		return y, last - x
	case 7:
		return last - y, last - x
	case 8:
		return last - y, x
	}
	return x, y
}

// orientation reads how a camera was held from the EXIF data of a JPEG. It is
// 1, upright, when that is missing or damaged.
func orientation(d []byte) int {
	for i := 2; i+4 <= len(d) && d[i] == 0xff && d[i+1] != 0xda; {
		n := int(binary.BigEndian.Uint16(d[i+2:]))
		end := i + 2 + n
		if n < 2 || end > len(d) {
			return 1
		}
		if part, ok := bytes.CutPrefix(d[i+4:end], []byte("Exif\x00\x00")); ok && d[i+1] == 0xe1 {
			return tiffOrientation(part)
		}
		i = end
	}
	return 1
}

func tiffOrientation(d []byte) int {
	if len(d) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if d[0] == 'I' {
		order = binary.LittleEndian
	}
	at := uint64(order.Uint32(d[4:]))
	if at+2 > uint64(len(d)) {
		return 1
	}
	count := order.Uint16(d[at:])
	for i := range uint64(count) {
		e := at + 2 + 12*i
		if e+12 > uint64(len(d)) {
			return 1
		}
		if order.Uint16(d[e:]) == 0x0112 {
			if v := int(order.Uint16(d[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}
