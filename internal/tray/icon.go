package tray

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"math"
)

//go:embed assets/sleeklocal.ico
var embeddedAppIconICO []byte

// IconEntry represents a single image frame extracted from the embedded SleekLocal .ico.
type IconEntry struct {
	Width  int
	Height int
	Data   []byte
}

// AppIconICO returns a copy of the official multi-resolution SleekLocal .ico bytes.
func AppIconICO() []byte {
	out := make([]byte, len(embeddedAppIconICO))
	copy(out, embeddedAppIconICO)
	return out
}

// AppIconEntries parses all image entries inside the embedded SleekLocal .ico file.
func AppIconEntries() ([]IconEntry, error) {
	b := embeddedAppIconICO
	if len(b) < 6 {
		return nil, fmt.Errorf("embedded sleeklocal.ico too short (%d bytes)", len(b))
	}
	if binary.LittleEndian.Uint16(b[0:2]) != 0 || binary.LittleEndian.Uint16(b[2:4]) != 1 {
		return nil, fmt.Errorf("invalid ICO header in sleeklocal.ico")
	}
	count := int(binary.LittleEndian.Uint16(b[4:6]))
	if count <= 0 || len(b) < 6+count*16 {
		return nil, fmt.Errorf("invalid ICO directory count %d", count)
	}
	entries := make([]IconEntry, 0, count)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(b[off])
		if w == 0 {
			w = 256
		}
		h := int(b[off+1])
		if h == 0 {
			h = 256
		}
		size := int(binary.LittleEndian.Uint32(b[off+8 : off+12]))
		imgOff := int(binary.LittleEndian.Uint32(b[off+12 : off+16]))
		if imgOff < 0 || size <= 0 || imgOff+size > len(b) {
			return nil, fmt.Errorf("ICO entry %d out of bounds", i)
		}
		frame := make([]byte, size)
		copy(frame, b[imgOff:imgOff+size])
		entries = append(entries, IconEntry{
			Width:  w,
			Height: h,
			Data:   frame,
		})
	}
	return entries, nil
}

// AppIconResource selects the closest icon frame from the embedded SleekLocal .ico
// suitable for passing directly to Win32 CreateIconFromResourceEx (supports both PNG and DIB frames).
func AppIconResource(desiredSize int) ([]byte, int) {
	if desiredSize <= 0 {
		desiredSize = 32
	}
	entries, err := AppIconEntries()
	if err != nil || len(entries) == 0 {
		return nil, 0
	}
	best := entries[0]
	bestDiff := math.MaxInt
	for _, e := range entries {
		diff := e.Width - desiredSize
		if diff < 0 {
			diff = -diff
		}
		// Prefer exact match, then smallest >= desiredSize, then closest overall.
		if diff < bestDiff || (diff == bestDiff && e.Width >= desiredSize && best.Width < desiredSize) {
			best = e
			bestDiff = diff
		}
	}
	return best.Data, best.Width
}
