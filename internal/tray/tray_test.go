package tray

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestEmbeddedSleekLocalICOValid(t *testing.T) {
	ico := AppIconICO()
	if len(ico) < 22 {
		t.Fatalf("expected valid embedded sleeklocal.ico, got %d bytes", len(ico))
	}
	if binary.LittleEndian.Uint16(ico[0:2]) != 0 || binary.LittleEndian.Uint16(ico[2:4]) != 1 {
		t.Fatalf("invalid ICO header: %x", ico[:6])
	}
	entries, err := AppIconEntries()
	if err != nil {
		t.Fatalf("AppIconEntries failed: %v", err)
	}
	if len(entries) < 4 {
		t.Fatalf("expected multi-size ICO (>=4 frames), got %d", len(entries))
	}

	for _, want := range []int{16, 32, 48, 256} {
		data, dim := AppIconResource(want)
		if dim != want || len(data) == 0 {
			t.Fatalf("AppIconResource(%d) = dim %d (%d bytes), want dim %d", want, dim, len(data), want)
		}
		if bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}) {
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("PNG decode for %dx%d ICO frame failed: %v", want, want, err)
			}
			if img.Bounds().Dx() != want || img.Bounds().Dy() != want {
				t.Fatalf("PNG frame dims %dx%d, want %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), want, want)
			}
		}
	}
}
