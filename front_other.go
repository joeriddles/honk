//go:build !darwin

package main

import "unsafe"

// toFront does nothing: Show and Focus bring a window to the front on Linux.
func toFront(unsafe.Pointer) {}
