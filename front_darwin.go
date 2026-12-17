package main

/*
void honkFront(void *window);
*/
import "C"

import "unsafe"

// toFront brings the native window to the front.
func toFront(window unsafe.Pointer) {
	if window != nil {
		C.honkFront(window)
	}
}
