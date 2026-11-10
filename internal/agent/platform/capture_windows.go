//go:build windows

package platform

import (
	"errors"
	"image"

	"github.com/kbinani/screenshot"
)

// capturePrimaryDisplay grabs the monitor whose top-left corner is the origin
// of the virtual screen, which is the primary monitor by definition.
func capturePrimaryDisplay() (*image.RGBA, error) {
	n := screenshot.NumActiveDisplays()
	if n == 0 {
		return nil, errors.New("no display is attached")
	}
	for i := range n {
		b := screenshot.GetDisplayBounds(i)
		if b.Min.X == 0 && b.Min.Y == 0 {
			return screenshot.CaptureDisplay(i)
		}
	}
	return screenshot.CaptureDisplay(0)
}
