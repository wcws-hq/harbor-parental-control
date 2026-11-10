#ifndef HARBOR_NATIVE_DARWIN_H
#define HARBOR_NATIVE_DARWIN_H

// Thin wrappers over CoreGraphics and AppKit used by the macOS UserSide.
// Every function is safe to call from any thread unless noted.

// Screen lock state of the calling GUI session. Returns 0 and sets *locked
// (1 when the screen is locked or this session is not on the console), or -1
// when there is no GUI session.
int harbor_session_locked(int *locked);

// Frontmost application name and the title of its topmost normal window.
// Both strings are malloc'd and owned by the caller. The title is empty when
// macOS withholds it (no Screen Recording permission). Returns -1 when there
// is no frontmost application.
int harbor_foreground(char **app, char **title);

// 1 when Screen Recording access is granted. When request is non-zero and
// access is missing, asks macOS to show its permission prompt once.
int harbor_screen_access(int request);

// Captures the main display into a malloc'd RGBA buffer (premultiplied, opaque).
// Returns -1 on failure.
int harbor_capture(unsigned char **pixels, int *width, int *height);

// Calls the private SACLockScreenImmediate. Returns -1 when it is unavailable.
int harbor_lock_screen(void);

// Executable path and owning user id of process pid, for the service to check
// who holds a connection. path receives at most pathLen bytes, terminated.
// Returns -1 when the process is gone or cannot be inspected.
int harbor_process_info(int pid, char *path, int pathLen, unsigned int *uid);

#endif
