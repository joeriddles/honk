#import <AppKit/AppKit.h>
#include <stdlib.h>
#include <string.h>

// The icons are 32 pixels square: systray shows them at 16 points, so they
// are sharp on Retina screens.
static const CGFloat kSize = 32;

static void *pngBytes(NSBitmapImageRep *rep, int *n) {
  NSData *d = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
  *n = (int)d.length;
  void *out = malloc(d.length);
  memcpy(out, d.bytes, d.length);
  return out;
}

static NSBitmapImageRep *canvas(void) {
  NSBitmapImageRep *rep = [[NSBitmapImageRep alloc]
      initWithBitmapDataPlanes:NULL pixelsWide:kSize pixelsHigh:kSize bitsPerSample:8
               samplesPerPixel:4 hasAlpha:YES isPlanar:NO colorSpaceName:NSDeviceRGBColorSpace
                   bytesPerRow:0 bitsPerPixel:0];
  [NSGraphicsContext saveGraphicsState];
  NSGraphicsContext.currentContext = [NSGraphicsContext graphicsContextWithBitmapImageRep:rep];
  return rep;
}

static NSImage *symbol(NSString *name, NSArray<NSColor *> *palette) {
  NSImageSymbolConfiguration *c = [NSImageSymbolConfiguration configurationWithPointSize:kSize weight:NSFontWeightSemibold];
  if (palette) {
    c = [c configurationByApplyingConfiguration:[NSImageSymbolConfiguration configurationWithPaletteColors:palette]];
  }
  return [[NSImage imageWithSystemSymbolName:name accessibilityDescription:nil] imageWithSymbolConfiguration:c];
}

// gooseInk draws the goose emoji large and crops it to its pixels. The
// glyph box of an emoji is larger than its ink, and its device metrics are
// not right, so the pixels are the only true measure.
static NSImage *gooseInk(void) {
  const int big = 128;
  NSBitmapImageRep *rep = [[NSBitmapImageRep alloc]
      initWithBitmapDataPlanes:NULL pixelsWide:big pixelsHigh:big bitsPerSample:8
               samplesPerPixel:4 hasAlpha:YES isPlanar:NO colorSpaceName:NSDeviceRGBColorSpace
                   bytesPerRow:0 bitsPerPixel:0];
  [NSGraphicsContext saveGraphicsState];
  NSGraphicsContext.currentContext = [NSGraphicsContext graphicsContextWithBitmapImageRep:rep];
  [@"🪿" drawAtPoint:NSMakePoint(8, 8) withAttributes:@{NSFontAttributeName : [NSFont systemFontOfSize:big * 0.7]}];
  [NSGraphicsContext restoreGraphicsState];

  int minX = big, minY = big, maxX = -1, maxY = -1;
  unsigned char *px = rep.bitmapData;
  for (int y = 0; y < big; y++) {
    for (int x = 0; x < big; x++) {
      if (px[y * rep.bytesPerRow + x * 4 + 3] > 8) {
        minX = MIN(minX, x); maxX = MAX(maxX, x);
        minY = MIN(minY, y); maxY = MAX(maxY, y);
      }
    }
  }
  if (maxX < 0) {
    return nil;
  }
  // Rows in bitmapData run from the top; NSImage points run from the bottom.
  NSRect ink = NSMakeRect(minX, big - 1 - maxY, maxX - minX + 1, maxY - minY + 1);
  NSImage *full = [[NSImage alloc] initWithSize:NSMakeSize(big, big)];
  [full addRepresentation:rep];
  return [NSImage imageWithSize:ink.size flipped:NO drawingHandler:^BOOL(NSRect dst) {
    [full drawInRect:dst fromRect:ink operation:NSCompositingOperationSourceOver fraction:1];
    return YES;
  }];
}

// honkBadgeIcon draws the goose emoji with an update badge on its lower
// right corner, and a clear ring around the badge. It gives PNG bytes that
// the caller frees, or NULL.
void *honkBadgeIcon(int *n) {
  @autoreleasepool {
    NSBitmapImageRep *rep = canvas();
    NSImage *goose = gooseInk();
    if (goose) {
      NSSize gs = goose.size;
      CGFloat k = kSize / MAX(gs.width, gs.height);
      NSSize d = NSMakeSize(gs.width * k, gs.height * k);
      [goose drawInRect:NSMakeRect((kSize - d.width) / 2, (kSize - d.height) / 2, d.width, d.height)];
    }

    NSRect badge = NSMakeRect(kSize * 0.58, 0, kSize * 0.42, kSize * 0.42);
    NSGraphicsContext.currentContext.compositingOperation = NSCompositingOperationClear;
    [[NSBezierPath bezierPathWithOvalInRect:NSInsetRect(badge, -1.5, -1.5)] fill];
    NSGraphicsContext.currentContext.compositingOperation = NSCompositingOperationSourceOver;
    NSImage *arrow = symbol(@"arrow.up.circle.fill", @[ NSColor.whiteColor, NSColor.systemBlueColor ]);
    [arrow drawInRect:badge];
    [NSGraphicsContext restoreGraphicsState];
    return arrow ? pngBytes(rep, n) : NULL;
  }
}

// honkUpdateItemIcon draws the update symbol alone, for a template icon in
// the menu.
void *honkUpdateItemIcon(int *n) {
  @autoreleasepool {
    NSBitmapImageRep *rep = canvas();
    NSImage *arrow = symbol(@"arrow.up.circle", nil);
    [arrow drawInRect:NSMakeRect(1, 1, kSize - 2, kSize - 2)];
    [NSGraphicsContext restoreGraphicsState];
    return arrow ? pngBytes(rep, n) : NULL;
  }
}
