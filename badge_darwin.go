package main

/*
#include <stdlib.h>

void *honkBadgeIcon(int *n);
void *honkUpdateItemIcon(int *n);
*/
import "C"

import "unsafe"

// badgeIcons draws the menubar goose with an update badge, and the icon of
// the update row in the menu. Each is nil when macOS cannot draw it.
func badgeIcons() (goose, item []byte) {
	// Go does not fix when it reads n relative to the call, so each call is a statement.
	var n C.int
	p := C.honkBadgeIcon(&n)
	goose = cBytes(p, n)
	p = C.honkUpdateItemIcon(&n)
	item = cBytes(p, n)
	return goose, item
}

// cBytes copies n bytes at p into Go memory and frees p.
func cBytes(p unsafe.Pointer, n C.int) []byte {
	if p == nil {
		return nil
	}
	defer C.free(p)
	return C.GoBytes(p, n)
}
