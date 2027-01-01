package server

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
)

const maxIconUploadBytes = 8 << 20 // 8 MB safety cap

// SaveServerIcon decodes a PNG, JPEG, or GIF image, center-crops it to a square,
// resizes smoothly to 64x64 pixels (required by Minecraft), and saves server-icon.png atomically.
func SaveServerIcon(serverDir string, r io.Reader) error {
	raw, err := io.ReadAll(io.LimitReader(r, maxIconUploadBytes+1))
	if err != nil {
		return fmt.Errorf("read image: %w", err)
	}
	if len(raw) > maxIconUploadBytes {
		return fmt.Errorf("image must be 8 MB or smaller")
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("unsupported or invalid image (use PNG, JPEG, or GIF): %w", err)
	}

	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return fmt.Errorf("image has empty dimensions")
	}

	// Center-crop to square.
	side := w
	if h < side {
		side = h
	}
	ox := b.Min.X + (w-side)/2
	oy := b.Min.Y + (h-side)/2

	dst := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for dy := 0; dy < 64; dy++ {
		sy := float64(oy) + (float64(dy)+0.5)*float64(side)/64.0 - 0.5
		y0 := int(sy)
		fy := sy - float64(y0)
		if y0 < oy {
			y0, fy = oy, 0
		}
		y1 := y0 + 1
		if y1 >= oy+side {
			y1 = oy + side - 1
		}
		for dx := 0; dx < 64; dx++ {
			sx := float64(ox) + (float64(dx)+0.5)*float64(side)/64.0 - 0.5
			x0 := int(sx)
			fx := sx - float64(x0)
			if x0 < ox {
				x0, fx = ox, 0
			}
			x1 := x0 + 1
			if x1 >= ox+side {
				x1 = ox + side - 1
			}
			c00 := color.NRGBAModel.Convert(src.At(x0, y0)).(color.NRGBA)
			c10 := color.NRGBAModel.Convert(src.At(x1, y0)).(color.NRGBA)
			c01 := color.NRGBAModel.Convert(src.At(x0, y1)).(color.NRGBA)
			c11 := color.NRGBAModel.Convert(src.At(x1, y1)).(color.NRGBA)
			lerp := func(a, b, c, d uint8) uint8 {
				top := float64(a)*(1-fx) + float64(b)*fx
				bot := float64(c)*(1-fx) + float64(d)*fx
				v := top*(1-fy) + bot*fy + 0.5
				if v < 0 {
					return 0
				}
				if v > 255 {
					return 255
				}
				return uint8(v)
			}
			dst.SetNRGBA(dx, dy, color.NRGBA{
				R: lerp(c00.R, c10.R, c01.R, c11.R),
				G: lerp(c00.G, c10.G, c01.G, c11.G),
				B: lerp(c00.B, c10.B, c01.B, c11.B),
				A: lerp(c00.A, c10.A, c01.A, c11.A),
			})
		}
	}

	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return fmt.Errorf("encode 64x64 PNG: %w", err)
	}
	return writeFileAtomic(filepath.Join(serverDir, "server-icon.png"), out.Bytes(), 0o644)
}

// HasServerIcon reports whether server-icon.png exists for the server.
func HasServerIcon(serverDir string) bool {
	info, err := os.Stat(filepath.Join(serverDir, "server-icon.png"))
	return err == nil && !info.IsDir() && info.Size() > 0
}
