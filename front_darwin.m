#import <AppKit/AppKit.h>

// honkFront brings honk and the window to the front. honk is an accessory
// app, and macOS 14 can ignore activateIgnoringOtherApps, which Wails calls.
// orderFrontRegardless shows the window in front even if macOS does not
// make honk the active app.
void honkFront(void *window) {
  dispatch_async(dispatch_get_main_queue(), ^{
    NSWindow *w = (__bridge NSWindow *)window;
    if (@available(macOS 14, *)) {
      [NSApp activate];
    } else {
      [NSApp activateIgnoringOtherApps:YES];
    }
    [w orderFrontRegardless];
    [w makeKeyWindow];
  });
}
