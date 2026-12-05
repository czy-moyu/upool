package capture

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func makePNG(t *testing.T, w, h, cyanRows int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{90, 120, 160, 255}
			if y < cyanRows {
				c = color.RGBA{0, 255, 255, 255}
			}
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCyanFraction(t *testing.T) {
	for _, c := range []struct {
		rows int
		want float64
	}{{0, 0}, {10, 0.1}, {100, 1}} {
		f, err := CyanFraction(makePNG(t, 50, 100, c.rows))
		if err != nil || f < c.want-0.001 || f > c.want+0.001 {
			t.Errorf("rows %d: fraction %v err %v, want %v", c.rows, f, err, c.want)
		}
	}
}

func TestImageFromFileAndInline(t *testing.T) {
	data := makePNG(t, 4, 4, 4)
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "Shots"), 0o755)
	os.WriteFile(filepath.Join(root, "Shots", "a.png"), data, 0o644)
	got, err := Image("Shots/a.png", root, nil)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("relative path: %v", err)
	}
	out := []byte(`{"width":4,"height":4,"image":"` + base64.StdEncoding.EncodeToString(data) + `"}`)
	got, err = Image("", root, out)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("inline: %v", err)
	}
	if _, err := Image("", root, []byte(`{"bytes":10}`)); err == nil {
		t.Fatal("expected an error without an image")
	}
}
