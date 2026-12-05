// Package capture checks Game view screenshots for Unity's placeholder frames.
//
// Right after a Game view opens, and while a shader is still being compiled,
// Unity draws solid cyan (0,255,255) where the real image will appear. A
// screenshot taken in that window shows cyan instead of the game, which an
// agent may then "fix" in the game. The shim uses this package to notice such
// frames and capture again.
package capture

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
)

// PlaceholderThreshold is the share of pure-cyan pixels above which a frame
// is treated as containing placeholders.
const PlaceholderThreshold = 0.005

// CyanFraction returns the share of pixels that are exactly the placeholder
// cyan.
func CyanFraction(data []byte) (float64, error) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	return cyanFraction(img), nil
}

func cyanFraction(img image.Image) float64 {
	b := img.Bounds()
	total := b.Dx() * b.Dy()
	if total == 0 {
		return 0
	}
	cyan := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			if r <= 0x0505 && g >= 0xfafa && bl >= 0xfafa {
				cyan++
			}
		}
	}
	return float64(cyan) / float64(total)
}

var inlinePNG = regexp.MustCompile(`"(iVBORw0KGgo[A-Za-z0-9+/=]+)"`)

// Image returns the PNG a capture produced: the file at outputPath (resolved
// against root when relative) or, without one, the base64 image inline in
// the command output.
func Image(outputPath, root string, stdout []byte) ([]byte, error) {
	if outputPath != "" {
		if !filepath.IsAbs(outputPath) {
			outputPath = filepath.Join(root, outputPath)
		}
		return os.ReadFile(outputPath)
	}
	m := inlinePNG.FindSubmatch(stdout)
	if m == nil {
		return nil, errors.New("no image in the capture output")
	}
	return base64.StdEncoding.DecodeString(string(m[1]))
}
