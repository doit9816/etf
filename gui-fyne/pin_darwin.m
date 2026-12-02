//go:build darwin

// pin_darwin.m - 贴图浮窗（无边框置顶 NSWindow）+ Carbon 全局热键
// 编译进 gui-fyne 包，由 shot_mac.go 调用。

#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>
#import <CoreGraphics/CoreGraphics.h>
#include "pin_darwin.h"

#define ETF_MAX_PINS 32

static NSMutableArray<NSWindow *> *gPins = nil;
static void (*gHotkeyHandler)(int) = NULL;

/* ---------------- 贴图窗口视图 ---------------- */

@interface ETFPinView : NSImageView
@property(nonatomic, assign) double baseWidth;
@property(nonatomic, assign) double baseHeight;
@end

@implementation ETFPinView

- (BOOL)acceptsFirstMouse:(NSEvent *)event {
    return YES;
}

- (void)mouseDown:(NSEvent *)event {
    if (event.clickCount >= 2) {
        NSWindow *w = [self window];
        [w orderOut:nil];
        [w close];
        return;
    }
    [super mouseDown:event]; // 交给 movableByWindowBackground 实现拖动
}

- (void)scrollWheel:(NSEvent *)event {
    NSWindow *w = [self window];
    if (!w) return;
    double k = event.scrollingDeltaY > 0 ? 1.1 : 0.9;
    NSRect f = [w frame];
    double nw = f.size.width * k;
    double nh = f.size.height * k;
    if (nw < 40 || nh < 40 || nw > 6000 || nh > 6000) return;
    NSRect nf = NSMakeRect(f.origin.x + (f.size.width - nw) / 2.0,
                           f.origin.y + (f.size.height - nh) / 2.0, nw, nh);
    [w setFrame:nf display:YES];
}

@end

static void etfPinCreateOnMain(NSString *path, int x, int y, double scale) {
    if (gPins == nil) {
        gPins = [[NSMutableArray alloc] init];
    }
    if ((int)[gPins count] >= ETF_MAX_PINS) {
        NSWindow *old = [gPins firstObject];
        [old orderOut:nil];
        [old close];
        [gPins removeObjectAtIndex:0];
    }

    NSImage *img = [[NSImage alloc] initWithContentsOfFile:path];
    if (img == nil) return;

    NSSize sz = [img size]; // 点尺寸（Retina 的 2x PNG 已自动除以 backing scale）
    double k = (scale > 0 ? scale : 1.0);
    // scale<=0 时自动缩到主屏 3/4 以内，免得整屏铺满
    if (scale <= 0) {
        NSRect sf = [[NSScreen mainScreen] frame];
        double maxW = sf.size.width * 0.75;
        double maxH = sf.size.height * 0.75;
        if (maxW > 0 && sz.width > maxW) k = maxW / sz.width;
        if (maxH > 0 && sz.height * k > maxH) k = maxH / sz.height;
    }
    double w = sz.width * k;
    double h = sz.height * k;
    if (w < 20) w = 20;
    if (h < 20) h = 20;

    NSRect frame = NSMakeRect((double)x, (double)y, w, h);
    NSWindow *win = [[NSWindow alloc] initWithContentRect:frame
                                                styleMask:NSWindowStyleMaskBorderless
                                                  backing:NSBackingStoreBuffered
                                                    defer:NO];
    [win setLevel:NSFloatingWindowLevel];
    [win setOpaque:NO];
    [win setBackgroundColor:[NSColor clearColor]];
    [win setHasShadow:YES];
    [win setReleasedWhenClosed:NO];
    [win setMovableByWindowBackground:YES];
    [win setCollectionBehavior:NSWindowCollectionBehaviorCanJoinAllSpaces |
                               NSWindowCollectionBehaviorFullScreenAuxiliary];

    ETFPinView *view = [[ETFPinView alloc] initWithFrame:NSMakeRect(0, 0, w, h)];
    [view setImageScaling:NSImageScaleAxesIndependently];
    [view setImage:img];
    [win setContentView:view];

    [win orderFrontRegardless];
    [gPins addObject:win];
}

void etfPinCreate(const char *path, int x, int y, double scale) {
    if (path == NULL) return;
    NSString *p = [NSString stringWithUTF8String:path];
    dispatch_async(dispatch_get_main_queue(), ^{
      etfPinCreateOnMain(p, x, y, scale);
    });
}

void etfPinHideAll(int hide) {
    dispatch_async(dispatch_get_main_queue(), ^{
      if (gPins == nil) return;
      for (NSWindow *w in gPins) {
          if (hide) {
              [w orderOut:nil];
          } else {
              [w orderFrontRegardless];
          }
      }
    });
}

void etfPinCloseAll(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
      if (gPins == nil) return;
      for (NSWindow *w in gPins) {
          [w orderOut:nil];
          [w close];
      }
      [gPins removeAllObjects];
    });
}

/* ---------------- 全局热键（Carbon） ---------------- */

static EventHotKeyRef gHotkeyRefs[8] = {0};
static int gHotkeyIds[8] = {0};
static int gHotkeyInstalled = 0;

static OSStatus etfHotkeyHandler(EventHandlerCallRef next, EventRef event, void *userData) {
    EventHotKeyID hk;
    GetEventParameter(event, kEventParamDirectObject, typeEventHotKeyID, NULL,
                      sizeof(hk), NULL, &hk);
    if (gHotkeyHandler) {
        gHotkeyHandler((int)hk.id);
    }
    return noErr;
}

void etfHotkeySetHandler(void (*fn)(int)) {
    gHotkeyHandler = fn;
}

// goHotkeyDispatch 由 cgo 的 //export 生成，这里只声明
extern void goHotkeyDispatch(int id);

void etfHotkeyInstallHandler(void) {
    etfHotkeySetHandler(goHotkeyDispatch);
}

int etfHotkeyRegister(int id, unsigned int keyCode, unsigned int mods) {
    if (id < 0 || id >= 8) return -1;

    dispatch_async(dispatch_get_main_queue(), ^{
      if (!gHotkeyInstalled) {
          EventTypeSpec spec = {kEventClassKeyboard, kEventHotKeyPressed};
          InstallApplicationEventHandler(&etfHotkeyHandler, 1, &spec, NULL, NULL);
          gHotkeyInstalled = 1;
      }
    });

    // 先注销同 id 的旧热键
    if (gHotkeyRefs[id] != NULL) {
        UnregisterEventHotKey(gHotkeyRefs[id]);
        gHotkeyRefs[id] = NULL;
    }

    EventHotKeyID hkID;
    hkID.signature = 'ETF1';
    hkID.id = (UInt32)id;
    OSStatus st = RegisterEventHotKey((UInt32)keyCode, (UInt32)mods, hkID,
                                     GetApplicationEventTarget(), 0, &gHotkeyRefs[id]);
    if (st != noErr) {
        gHotkeyRefs[id] = NULL;
        return (int)st;
    }
    gHotkeyIds[id] = id;
    return 0;
}

void etfHotkeyUnregisterAll(void) {
    for (int i = 0; i < 8; i++) {
        if (gHotkeyRefs[i] != NULL) {
            UnregisterEventHotKey(gHotkeyRefs[i]);
            gHotkeyRefs[i] = NULL;
        }
    }
}

/* ---------------- 屏幕录制权限（macOS 10.15+） ---------------- */

int etfHasScreenPermission(void) {
    if (@available(macOS 10.15, *)) {
        return CGPreflightScreenCaptureAccess() ? 1 : 0;
    }
    return 1;
}

void etfRequestScreenPermission(void) {
    if (@available(macOS 10.15, *)) {
        CGRequestScreenCaptureAccess();
    }
}
