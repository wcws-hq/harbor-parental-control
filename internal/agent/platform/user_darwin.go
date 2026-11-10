//go:build darwin

package platform

/*
#cgo CFLAGS: -fobjc-arc -mmacosx-version-min=11.0
#cgo LDFLAGS: -framework AppKit -framework ApplicationServices -framework CoreGraphics -framework CoreFoundation -framework Foundation
#include <stdlib.h>
#include "native_darwin.h"
*/
import "C"

import (
	"errors"
	"image"
	"os/user"
	"strings"
	"sync"
	"unsafe"

	"harbor/internal/proto"
)

type darwinUser struct {
	screenPrompted sync.Once
	messages       messageSlots
}

func NewUserSide() UserSide { return &darwinUser{messages: newMessageSlots()} }

func (*darwinUser) CurrentUser() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Username)
}

func (*darwinUser) IsLocked() (bool, error) {
	var locked C.int
	if C.harbor_session_locked(&locked) != 0 {
		return false, errors.New("there is no graphical session")
	}
	return locked != 0, nil
}

func (*darwinUser) Foreground() (proto.Foreground, error) {
	var app, title *C.char
	if C.harbor_foreground(&app, &title) != 0 {
		return proto.Foreground{}, errors.New("there is no frontmost application")
	}
	defer C.free(unsafe.Pointer(app))
	defer C.free(unsafe.Pointer(title))
	return proto.Foreground{App: C.GoString(app), Title: C.GoString(title)}, nil
}

// LockScreen uses the private login framework call that the Lock Screen menu
// item uses. If macOS no longer offers it, the display is put to sleep, which
// locks the Mac only when System Settings > Lock Screen > "Require password
// after screen saver begins or display is turned off" is set to Immediately.
func (*darwinUser) LockScreen() error {
	if C.harbor_lock_screen() == 0 {
		return nil
	}
	_, err := runCmd("/usr/bin/pmset", "displaysleepnow")
	return err
}

func (u *darwinUser) Screenshot(maxWidth, quality int) ([]byte, int, int, error) {
	if C.harbor_screen_access(0) == 0 {
		u.screenPrompted.Do(func() { C.harbor_screen_access(1) })
		return nil, 0, 0, ErrPermission{What: "Screen Recording permission is needed for Harbor"}
	}
	if locked, err := u.IsLocked(); err == nil && locked {
		return nil, 0, 0, errors.New("the screen is locked")
	}
	var pix *C.uchar
	var w, h C.int
	if C.harbor_capture(&pix, &w, &h) != 0 {
		return nil, 0, 0, errors.New("the screen could not be captured")
	}
	defer C.free(unsafe.Pointer(pix))
	img := &image.RGBA{
		Pix:    C.GoBytes(unsafe.Pointer(pix), w*h*4),
		Stride: int(w) * 4,
		Rect:   image.Rect(0, 0, int(w), int(h)),
	}
	return encodeScreenshot(img, maxWidth, quality)
}

// Notify shows a banner and then a modal alert that closes itself after 20
// seconds. osascript receives the text as arguments, so no quoting is needed.
func (u *darwinUser) Notify(title, text string) error {
	return u.messages.start(func() {
		_, _ = runCmd("/usr/bin/osascript",
			"-e", "on run argv",
			"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
			"-e", "display alert (item 1 of argv) message (item 2 of argv) giving up after 20",
			"-e", "end run",
			title, text)
	})
}
