#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#include <libproc.h>
#import <CoreGraphics/CoreGraphics.h>
#include <dlfcn.h>
#include <stdlib.h>
#include <string.h>

#include "native_darwin.h"

int harbor_session_locked(int *locked) {
	CFDictionaryRef d = CGSessionCopyCurrentDictionary();
	if (d == NULL) {
		return -1;
	}
	int isLocked = 0;
	const void *v = CFDictionaryGetValue(d, CFSTR("CGSSessionScreenIsLocked"));
	if (v != NULL && CFGetTypeID(v) == CFBooleanGetTypeID() && CFBooleanGetValue((CFBooleanRef)v)) {
		isLocked = 1;
	}
	v = CFDictionaryGetValue(d, kCGSessionOnConsoleKey);
	if (v != NULL && CFGetTypeID(v) == CFBooleanGetTypeID() && !CFBooleanGetValue((CFBooleanRef)v)) {
		isLocked = 1;
	}
	CFRelease(d);
	*locked = isLocked;
	return 0;
}

int harbor_foreground(char **app, char **title) {
	@autoreleasepool {
		NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
		if (front == nil) {
			return -1;
		}
		NSString *name = front.localizedName;
		if (name == nil) {
			name = front.bundleIdentifier;
		}
		if (name == nil) {
			name = @"";
		}
		pid_t pid = front.processIdentifier;
		NSString *windowTitle = @"";
		CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID);
		if (list != NULL) {
			for (NSDictionary *w in (__bridge NSArray *)list) {
				if ([w[(__bridge NSString *)kCGWindowOwnerPID] intValue] != pid) {
					continue;
				}
				if ([w[(__bridge NSString *)kCGWindowLayer] intValue] != 0) {
					continue;
				}
				NSString *n = w[(__bridge NSString *)kCGWindowName];
				if (n != nil) {
					windowTitle = n;
				}
				break;
			}
			CFRelease(list);
		}
		*app = strdup(name.UTF8String);
		*title = strdup(windowTitle.UTF8String);
		return (*app != NULL && *title != NULL) ? 0 : -1;
	}
}

int harbor_screen_access(int request) {
	if (CGPreflightScreenCaptureAccess()) {
		return 1;
	}
	if (request) {
		CGRequestScreenCaptureAccess();
	}
	return 0;
}

int harbor_capture(unsigned char **pixels, int *width, int *height) {
	CGImageRef img = CGDisplayCreateImage(CGMainDisplayID());
	if (img == NULL) {
		return -1;
	}
	size_t w = CGImageGetWidth(img);
	size_t h = CGImageGetHeight(img);
	if (w == 0 || h == 0 || w > 32768 || h > 32768) {
		CGImageRelease(img);
		return -1;
	}
	unsigned char *buf = calloc(w * h, 4);
	if (buf == NULL) {
		CGImageRelease(img);
		return -1;
	}
	CGColorSpaceRef cs = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
	CGContextRef ctx = CGBitmapContextCreate(buf, w, h, 8, w * 4, cs, kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big);
	CGColorSpaceRelease(cs);
	if (ctx == NULL) {
		free(buf);
		CGImageRelease(img);
		return -1;
	}
	CGContextDrawImage(ctx, CGRectMake(0, 0, (CGFloat)w, (CGFloat)h), img);
	CGContextRelease(ctx);
	CGImageRelease(img);
	*pixels = buf;
	*width = (int)w;
	*height = (int)h;
	return 0;
}

int harbor_lock_screen(void) {
	void *lib = dlopen("/System/Library/PrivateFrameworks/login.framework/login", RTLD_LAZY);
	if (lib == NULL) {
		return -1;
	}
	int (*lock)(void) = (int (*)(void))dlsym(lib, "SACLockScreenImmediate");
	if (lock == NULL) {
		dlclose(lib);
		return -1;
	}
	lock();
	dlclose(lib);
	return 0;
}

int harbor_process_info(int pid, char *path, int pathLen, unsigned int *uid) {
	if (pathLen <= 0 || proc_pidpath(pid, path, (uint32_t)pathLen) <= 0) {
		return -1;
	}
	struct proc_bsdinfo info;
	if (proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &info, sizeof(info)) != (int)sizeof(info)) {
		return -1;
	}
	*uid = info.pbi_uid;
	return 0;
}
