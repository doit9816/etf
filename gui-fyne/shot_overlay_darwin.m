//go:build darwin

// shot_overlay_darwin.m - 微信式截图 overlay（macOS 原生 Cocoa 实现）
//
// 流程：Go 侧先用 screencapture 抓好全屏 PNG → 本文件创建顶置无边框窗口显示
// 暗化背景 → 拖拽框选 → 松手进入「调整态」：
//   · 8 个控制点（四角 + 四边中点），拖动改大小
//   · 拖选区内部整体移动
//   · 点选区外放弃当前选区重新框选
//   · 选区下方两行工具栏：画笔/直线/矩形/椭圆/箭头/文字/马赛克 + 撤销；
//     6 个色块 + 取消 + 复制
//   · 标注预览画在视图层，落笔才写抓屏位图（不存在拖动残影问题）
//   · 「复制」/Enter/双击 = 出图（写 PNG 到 outPath）；Esc/右键 = 取消
//
// 坐标约定：视图 isFlipped（原点左上、y 向下）；位图上下文是默认的 y 向上，
// 所有写位图的绘制都通过 ETFFlipRect / ETFFlipY 换算。

#import <Cocoa/Cocoa.h>
#import <CoreGraphics/CoreGraphics.h>
#include "shot_overlay_darwin.h"

/* ---------------- 常量 ---------------- */

#define ETF_TOOL_COUNT 7
#define ETF_COLOR_COUNT 6
#define ETF_MAX_BTNS 32
#define ETF_UNDO_MAX 20

static NSString *const kToolLabels[ETF_TOOL_COUNT] = {
    @"画笔", @"直线", @"矩形", @"椭圆", @"箭头", @"文字", @"马赛克"};

static const CGFloat kColorRGB[ETF_COLOR_COUNT][3] = {
    {235, 72, 72},  {255, 196, 0},   {72, 200, 120},
    {72, 140, 255}, {255, 255, 255}, {24, 24, 24}};

// 按钮 id
enum {
    kBtnTool0 = 100, // 100..106
    kBtnUndo = 110,
    kBtnColor0 = 120, // 120..125
    kBtnCancel = 130,
    kBtnCopy = 131,
};

// 工具
enum {
    kToolNone = -1,
    kToolPen = 0,
    kToolLine,
    kToolRect,
    kToolEllipse,
    kToolArrow,
    kToolText,
    kToolMosaic,
};

// 控制点（顺时针，从左上角开始）
enum { kHNone = -1, kHNW = 0, kHN, kHNE, kHE, kHSE, kHS, kHSW, kHW };

// 拖拽模式
enum { kModeNone = 0, kModeMove, kModeResize };

// 几何（视图坐标，单位：点）
static const CGFloat kBtnW = 46;
static const CGFloat kBtnH = 26;
static const CGFloat kClrW = 22;
static const CGFloat kBarPad = 6;
static const CGFloat kBarGap = 4;
static const CGFloat kBarRow = 6;
static const CGFloat kBarOff = 10;
static const CGFloat kHandleTol = 7;
static const CGFloat kMinSel = 8;
static const CGFloat kPenWidth = 3;

typedef struct {
    int id;
    CGRect rc;
    int color; // >=0 表示色块索引，-1 表示文字按钮
} ETFShotBtn;

/* ---------------- 坐标换算 ---------------- */

static inline CGRect ETFFlipRect(CGRect r, CGFloat ph) {
    return CGRectMake(r.origin.x, ph - (r.origin.y + r.size.height), r.size.width, r.size.height);
}
static inline CGFloat ETFFlipY(CGFloat y, CGFloat ph) { return ph - y; }

/* ---------------- 撤销条目 ---------------- */

@interface ETFUndoEntry : NSObject
@property(nonatomic, assign) CGRect rect;  // 像素坐标（原点左上）
@property(nonatomic, strong) NSData *pixels; // RGBA 行优先
@end

@implementation ETFUndoEntry
@end

/* ---------------- 文本输入框（支持输入法） ---------------- */

@class ETFShotView;

@interface ETFShotTextField : NSTextField
// 手动引用计数（MRC）下不支持 weak；owner 是本控件的父视图，生命周期更长，assign 安全
@property(nonatomic, assign) ETFShotView *owner;
@end

/* ---------------- overlay 视图 ---------------- */

@interface ETFShotView : NSView <NSTextFieldDelegate> {
    // 位图
    CGContextRef _ctx; // 抓屏位图（可写，标注直接画进来）
    unsigned char *_bits;
    size_t _rowBytes;
    int _pw, _ph;     // 位图像素尺寸
    CGFloat _scale;   // 像素 / 点
    CGImageRef _bgCG; // 原始抓屏
    NSImage *_annoNS; // 当前含标注的整屏图（缓存）
    BOOL _annoDirty;

    // 选区（视图坐标）
    BOOL _hasSel;
    BOOL _dragging;
    BOOL _adjusting;
    NSPoint _sx, _cx;
    int _mode;
    int _handle;
    int _hoverHandle;
    NSPoint _off;

    // 标注
    int _tool;
    int _colorIndex;
    BOOL _drawing;
    NSPoint _as, _ac;        // 笔画起止（视图坐标）
    NSMutableArray *_penPts; // 画笔预览点（NSValue/NSPoint）
    NSMutableArray *_undo;   // ETFUndoEntry

    // 工具栏
    ETFShotBtn _btns[ETF_MAX_BTNS];
    int _btnCount;
    int _hoverBtn;
    CGRect _barRect;

    // 文字
    BOOL _textMode;
    ETFShotTextField *_tf;
    NSPoint _textPt;

    // 结果
    BOOL _finished;
    BOOL _ok;
    NSString *_outPath;
}
- (instancetype)initWithFrame:(NSRect)frame bgPath:(NSString *)bgPath outPath:(NSString *)outPath;
- (BOOL)run;
- (void)cancelText;
@end

@implementation ETFShotTextField
- (void)cancelOperation:(id)sender {
    [self.owner cancelText];
}
@end

@implementation ETFShotView

- (instancetype)initWithFrame:(NSRect)frame bgPath:(NSString *)bgPath outPath:(NSString *)outPath {
    self = [super initWithFrame:frame];
    if (!self) return nil;

    _outPath = [outPath copy];
    _tool = kToolNone;
    _colorIndex = 0;
    _hoverHandle = kHNone;
    _hoverBtn = -1;
    _penPts = [NSMutableArray array];
    _undo = [NSMutableArray array];
    _annoDirty = YES;

    NSData *d = [NSData dataWithContentsOfFile:bgPath];
    NSBitmapImageRep *rep = d ? [NSBitmapImageRep imageRepWithData:d] : nil;
    CGImageRef img = rep ? [rep CGImage] : NULL;
    if (!img) return nil;
    _bgCG = CGImageRetain(img);
    _pw = (int)CGImageGetWidth(img);
    _ph = (int)CGImageGetHeight(img);

    CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
    _ctx = CGBitmapContextCreate(NULL, (size_t)_pw, (size_t)_ph, 8, 0, cs,
                                 (CGBitmapInfo)kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big);
    CGColorSpaceRelease(cs);
    if (!_ctx) return nil;
    _rowBytes = CGBitmapContextGetBytesPerRow(_ctx);
    _bits = (unsigned char *)CGBitmapContextGetData(_ctx);
    // 默认 y 向上坐标系下 DrawImage 即为正向
    CGContextDrawImage(_ctx, CGRectMake(0, 0, _pw, _ph), _bgCG);

    CGFloat vw = frame.size.width > 0 ? frame.size.width : 1;
    _scale = (CGFloat)_pw / vw;

    return self;
}

- (void)dealloc {
    if (_ctx) CGContextRelease(_ctx);
    if (_bgCG) CGImageRelease(_bgCG);
    [super dealloc];
}

- (BOOL)isFlipped { return YES; }
- (BOOL)acceptsFirstResponder { return YES; }
- (BOOL)acceptsFirstMouse:(NSEvent *)event { return YES; }

/* ---------------- 选区几何 ---------------- */

- (CGRect)selRect {
    CGFloat l = MIN(_sx.x, _cx.x), r = MAX(_sx.x, _cx.x);
    CGFloat t = MIN(_sx.y, _cx.y), b = MAX(_sx.y, _cx.y);
    return CGRectMake(l, t, r - l, b - t);
}

// 选区像素矩形（夹进位图范围）
- (CGRect)selPx {
    CGRect r = [self selRect];
    CGFloat l = floor(r.origin.x * _scale);
    CGFloat t = floor(r.origin.y * _scale);
    CGFloat rr = ceil((r.origin.x + r.size.width) * _scale);
    CGFloat bb = ceil((r.origin.y + r.size.height) * _scale);
    if (l < 0) l = 0;
    if (t < 0) t = 0;
    if (rr > _pw) rr = _pw;
    if (bb > _ph) bb = _ph;
    if (rr < l) rr = l;
    if (bb < t) bb = t;
    return CGRectMake(l, t, rr - l, bb - t);
}

- (NSPoint)handlesAt:(int)i {
    CGRect r = [self selRect];
    CGFloat mx = r.origin.x + r.size.width / 2, my = r.origin.y + r.size.height / 2;
    switch (i) {
        case kHNW: return NSMakePoint(r.origin.x, r.origin.y);
        case kHN:  return NSMakePoint(mx, r.origin.y);
        case kHNE: return NSMakePoint(r.origin.x + r.size.width, r.origin.y);
        case kHE:  return NSMakePoint(r.origin.x + r.size.width, my);
        case kHSE: return NSMakePoint(r.origin.x + r.size.width, r.origin.y + r.size.height);
        case kHS:  return NSMakePoint(mx, r.origin.y + r.size.height);
        case kHSW: return NSMakePoint(r.origin.x, r.origin.y + r.size.height);
        default:   return NSMakePoint(r.origin.x, my);
    }
}

- (int)hitHandle:(NSPoint)p {
    if (!_adjusting) return kHNone;
    for (int i = 0; i < 8; i++) {
        NSPoint h = [self handlesAt:i];
        if (fabs(p.x - h.x) <= kHandleTol && fabs(p.y - h.y) <= kHandleTol) return i;
    }
    return kHNone;
}

- (BOOL)inSel:(NSPoint)p {
    return NSPointInRect(p, [self selRect]);
}

/* ---------------- 工具栏布局 ---------------- */

- (void)layoutBar {
    _btnCount = 0;
    if (!_adjusting) return;
    CGRect s = [self selRect];
    CGFloat vw = self.bounds.size.width, vh = self.bounds.size.height;

    CGFloat row1 = ETF_TOOL_COUNT * kBtnW + ETF_TOOL_COUNT * kBarGap + 6 + kBtnW;
    CGFloat row2 = ETF_COLOR_COUNT * (kClrW + kBarGap) + 12 + kBtnW + kBarGap + kBtnW;
    CGFloat barW = row1 + 2 * kBarPad;
    if (row2 + 2 * kBarPad > barW) barW = row2 + 2 * kBarPad;
    CGFloat barH = kBtnH * 2 + kBarRow + 2 * kBarPad;

    CGFloat x = s.origin.x + s.size.width - barW;
    if (x < 4) x = 4;
    if (x + barW > vw - 4) x = vw - 4 - barW;
    if (x < 4) x = 4;

    CGFloat y = s.origin.y + s.size.height + kBarOff;
    if (y + barH > vh - 4) y = s.origin.y - kBarOff - barH;
    if (y < 4) y = s.origin.y + s.size.height - barH - kBarOff;
    if (y < 4) y = 4;

    CGFloat y1 = y + kBarPad;
    CGFloat y2 = y1 + kBtnH + kBarRow;
    CGFloat bx = x + kBarPad;
    for (int i = 0; i < ETF_TOOL_COUNT; i++) {
        _btns[_btnCount++] = (ETFShotBtn){kBtnTool0 + i, CGRectMake(bx, y1, kBtnW, kBtnH), -1};
        bx += kBtnW + kBarGap;
    }
    bx += 6;
    _btns[_btnCount++] = (ETFShotBtn){kBtnUndo, CGRectMake(bx, y1, kBtnW, kBtnH), -1};

    bx = x + kBarPad;
    for (int i = 0; i < ETF_COLOR_COUNT; i++) {
        _btns[_btnCount++] = (ETFShotBtn){kBtnColor0 + i, CGRectMake(bx, y2 + 2, kClrW, kClrW), i};
        bx += kClrW + kBarGap;
    }
    bx += 12;
    _btns[_btnCount++] = (ETFShotBtn){kBtnCancel, CGRectMake(bx, y2, kBtnW, kBtnH), -1};
    bx += kBtnW + kBarGap;
    _btns[_btnCount++] = (ETFShotBtn){kBtnCopy, CGRectMake(bx, y2, kBtnW, kBtnH), -1};

    _barRect = CGRectMake(x, y, barW, barH);
}

- (int)hitBtn:(NSPoint)p {
    for (int i = 0; i < _btnCount; i++) {
        if (NSPointInRect(p, _btns[i].rc)) return i;
    }
    return -1;
}

/* ---------------- 位图绘制（标注落笔） ---------------- */

- (void)setStrokeStyle {
    const CGFloat *c = kColorRGB[_colorIndex];
    CGContextSetRGBStrokeColor(_ctx, c[0] / 255.0, c[1] / 255.0, c[2] / 255.0, 1.0);
    CGContextSetRGBFillColor(_ctx, c[0] / 255.0, c[1] / 255.0, c[2] / 255.0, 1.0);
    CGContextSetLineWidth(_ctx, kPenWidth * _scale);
    CGContextSetLineCap(_ctx, kCGLineCapRound);
    CGContextSetLineJoin(_ctx, kCGLineJoinRound);
}

// 视图坐标 → 位图像素坐标（原点左上）
- (CGPoint)pxOf:(NSPoint)p {
    return CGPointMake(p.x * _scale, p.y * _scale);
}

// 落笔前快照：把将被污染的像素矩形压栈（撤销用）
- (void)pushUndoForRect:(CGRect)pxRect {
    if (pxRect.size.width < 1 || pxRect.size.height < 1 || !_bits) return;
    int w = (int)pxRect.size.width, h = (int)pxRect.size.height;
    if (w <= 0 || h <= 0) return;
    NSMutableData *buf = [NSMutableData dataWithLength:(NSUInteger)w * h * 4];
    unsigned char *dst = (unsigned char *)buf.mutableBytes;
    for (int y = 0; y < h; y++) {
        size_t off = (size_t)((int)pxRect.origin.y + y) * _rowBytes + (size_t)((int)pxRect.origin.x) * 4;
        memcpy(dst + (size_t)y * w * 4, _bits + off, (size_t)w * 4);
    }
    ETFUndoEntry *e = [[ETFUndoEntry alloc] init];
    e.rect = pxRect;
    e.pixels = buf;
    [_undo addObject:e];
    while (_undo.count > ETF_UNDO_MAX) [_undo removeObjectAtIndex:0];
}

- (void)doUndo {
    [self commitText];
    if (_undo.count == 0) return;
    ETFUndoEntry *e = [_undo lastObject];
    [_undo removeLastObject];
    if (!e.pixels || !_bits) return;
    int w = (int)e.rect.size.width, h = (int)e.rect.size.height;
    if ((NSUInteger)w * h * 4 > e.pixels.length) return;
    const unsigned char *src = (const unsigned char *)e.pixels.bytes;
    for (int y = 0; y < h; y++) {
        size_t off = (size_t)((int)e.rect.origin.y + y) * _rowBytes + (size_t)((int)e.rect.origin.x) * 4;
        memcpy(_bits + off, src + (size_t)y * w * 4, (size_t)w * 4);
    }
    _annoDirty = YES;
    [self setNeedsDisplay:YES];
}

// 笔画包围盒（像素，左上原点；夹进选区）
- (CGRect)bboxOf:(NSPoint)a to:(NSPoint)b pad:(CGFloat)pad {
    CGPoint pa = [self pxOf:a], pb = [self pxOf:b];
    CGFloat l = MIN(pa.x, pb.x) - pad, r = MAX(pa.x, pb.x) + pad;
    CGFloat t = MIN(pa.y, pb.y) - pad, bt = MAX(pa.y, pb.y) + pad;
    CGRect sel = [self selPx];
    if (l < sel.origin.x) l = sel.origin.x;
    if (t < sel.origin.y) t = sel.origin.y;
    if (r > sel.origin.x + sel.size.width) r = sel.origin.x + sel.size.width;
    if (bt > sel.origin.y + sel.size.height) bt = sel.origin.y + sel.size.height;
    if (r < l) r = l;
    if (bt < t) bt = t;
    return CGRectMake(floor(l), floor(t), ceil(r - l), ceil(bt - t));
}

- (void)commitLine:(NSPoint)a to:(NSPoint)b {
    CGPoint pa = [self pxOf:a], pb = [self pxOf:b];
    CGContextMoveToPoint(_ctx, pa.x, ETFFlipY(pa.y, _ph));
    CGContextAddLineToPoint(_ctx, pb.x, ETFFlipY(pb.y, _ph));
    CGContextStrokePath(_ctx);
}

- (void)commitArrow:(NSPoint)a to:(NSPoint)b {
    [self commitLine:a to:b];
    CGFloat ang = atan2(b.y - a.y, b.x - a.x);
    CGFloat head = 12 + kPenWidth * 3;
    for (int i = 0; i < 2; i++) {
        CGFloat d = (i == 0) ? M_PI / 7 : -M_PI / 7;
        NSPoint h = NSMakePoint(b.x - head * cos(ang + d), b.y - head * sin(ang + d));
        [self commitLine:b to:h];
    }
}

- (void)applyMosaicFrom:(NSPoint)a to:(NSPoint)b {
    if (!_bits) return;
    CGRect sel = [self selPx];
    CGPoint pa = [self pxOf:a], pb = [self pxOf:b];
    int l = (int)floor(MIN(pa.x, pb.x)), r = (int)ceil(MAX(pa.x, pb.x));
    int t = (int)floor(MIN(pa.y, pb.y)), bt = (int)ceil(MAX(pa.y, pb.y));
    int sl = (int)sel.origin.x, st = (int)sel.origin.y;
    int sr = sl + (int)sel.size.width, sb = st + (int)sel.size.height;
    if (l < sl) l = sl;
    if (t < st) t = st;
    if (r > sr) r = sr;
    if (bt > sb) bt = sb;
    const int block = 10;
    for (int by = t; by < bt; by += block) {
        for (int bx = l; bx < r; bx += block) {
            int ex = MIN(bx + block, r), ey = MIN(by + block, bt);
            long sumR = 0, sumG = 0, sumB = 0;
            int n = 0;
            for (int yy = by; yy < ey; yy++) {
                unsigned char *row = _bits + (size_t)yy * _rowBytes;
                for (int xx = bx; xx < ex; xx++) {
                    unsigned char *p = row + (size_t)xx * 4;
                    sumR += p[0];
                    sumG += p[1];
                    sumB += p[2];
                    n++;
                }
            }
            if (n == 0) continue;
            unsigned char ar = (unsigned char)(sumR / n), ag = (unsigned char)(sumG / n),
                          ab = (unsigned char)(sumB / n);
            for (int yy = by; yy < ey; yy++) {
                unsigned char *row = _bits + (size_t)yy * _rowBytes;
                for (int xx = bx; xx < ex; xx++) {
                    unsigned char *p = row + (size_t)xx * 4;
                    p[0] = ar;
                    p[1] = ag;
                    p[2] = ab;
                    p[3] = 255;
                }
            }
        }
    }
    _annoDirty = YES;
}

// 落笔：把当前笔画真正写进位图
- (void)commitStroke:(NSPoint)a to:(NSPoint)b {
    CGContextSaveGState(_ctx);
    CGRect sel = [self selPx];
    CGContextClipToRect(_ctx, ETFFlipRect(sel, _ph));
    [self setStrokeStyle];

    CGFloat pad = (kPenWidth + 14) * _scale + 24 * _scale;
    switch (_tool) {
        case kToolPen: {
            if (_penPts.count >= 2) {
                CGFloat minX = CGFLOAT_MAX, minY = CGFLOAT_MAX, maxX = -CGFLOAT_MAX, maxY = -CGFLOAT_MAX;
                for (NSValue *v in _penPts) {
                    NSPoint p = [v pointValue];
                    minX = MIN(minX, p.x);
                    minY = MIN(minY, p.y);
                    maxX = MAX(maxX, p.x);
                    maxY = MAX(maxY, p.y);
                }
                [self pushUndoForRect:[self bboxOf:NSMakePoint(minX, minY) to:NSMakePoint(maxX, maxY) pad:pad]];
                for (NSUInteger i = 1; i < _penPts.count; i++) {
                    [self commitLine:[[_penPts objectAtIndex:i - 1] pointValue]
                                 to:[[_penPts objectAtIndex:i] pointValue]];
                }
            }
            break;
        }
        case kToolLine:
            [self pushUndoForRect:[self bboxOf:a to:b pad:pad]];
            [self commitLine:a to:b];
            break;
        case kToolRect: {
            [self pushUndoForRect:[self bboxOf:a to:b pad:pad]];
            CGContextStrokeRect(_ctx, ETFFlipRect([self bboxOf:a to:b pad:0], _ph));
            break;
        }
        case kToolEllipse: {
            [self pushUndoForRect:[self bboxOf:a to:b pad:pad]];
            CGContextStrokeEllipseInRect(_ctx, ETFFlipRect([self bboxOf:a to:b pad:0], _ph));
            break;
        }
        case kToolArrow:
            [self pushUndoForRect:[self bboxOf:a to:b pad:pad + 20 * _scale]];
            [self commitArrow:a to:b];
            break;
        case kToolMosaic: {
            [self pushUndoForRect:[self bboxOf:a to:b pad:0]];
            [self applyMosaicFrom:a to:b];
            break;
        }
        default:
            break;
    }
    CGContextRestoreGState(_ctx);
    _annoDirty = YES;
    [_penPts removeAllObjects];
}

/* ---------------- 文字 ---------------- */

- (void)beginTextAt:(NSPoint)p {
    [self commitText];
    _textMode = YES;
    _textPt = p;
    CGFloat fs = 22;
    NSRect f = NSMakeRect(p.x, p.y - fs, 320, fs + 10);
    _tf = [[ETFShotTextField alloc] initWithFrame:f];
    _tf.owner = self;
    _tf.font = [NSFont boldSystemFontOfSize:fs];
    const CGFloat *c = kColorRGB[_colorIndex];
    _tf.textColor = [NSColor colorWithCalibratedRed:c[0] / 255.0 green:c[1] / 255.0 blue:c[2] / 255.0 alpha:1];
    _tf.backgroundColor = [NSColor colorWithCalibratedWhite:1 alpha:0.9];
    _tf.drawsBackground = YES;
    _tf.bordered = YES;
    _tf.delegate = self;
    _tf.target = self;
    _tf.action = @selector(textCommitted:);
    [self addSubview:_tf];
    [self.window makeFirstResponder:_tf];
}

- (void)commitText {
    if (!_textMode) return;
    _textMode = NO;
    NSString *s = _tf ? [_tf.stringValue copy] : @"";
    if (_tf) {
        [_tf removeFromSuperview];
        _tf = nil;
        [self.window makeFirstResponder:self];
    }
    if (s.length == 0) return;

    CGFloat fs = 22 * _scale;
    const CGFloat *c = kColorRGB[_colorIndex];
    NSDictionary *attrs = @{
        NSFontAttributeName : [NSFont boldSystemFontOfSize:fs],
        NSForegroundColorAttributeName : [NSColor colorWithCalibratedRed:c[0] / 255.0
                                                                  green:c[1] / 255.0
                                                                   blue:c[2] / 255.0
                                                                  alpha:1]
    };
    NSSize sz = [s sizeWithAttributes:attrs];
    CGPoint px = [self pxOf:_textPt];
    CGRect sel = [self selPx];
    CGRect bb = CGRectMake(floor(px.x), floor(px.y), ceil(sz.width) + 8, ceil(sz.height) + 8);
    CGFloat maxR = sel.origin.x + sel.size.width, maxB = sel.origin.y + sel.size.height;
    if (bb.origin.x + bb.size.width > maxR) bb.size.width = MAX(0, maxR - bb.origin.x);
    if (bb.origin.y + bb.size.height > maxB) bb.size.height = MAX(0, maxB - bb.origin.y);
    if (bb.size.width < 1 || bb.size.height < 1) return;

    [self pushUndoForRect:bb];

    CGContextSaveGState(_ctx);
    CGContextClipToRect(_ctx, ETFFlipRect(sel, _ph));
    NSGraphicsContext *gc = [NSGraphicsContext graphicsContextWithCGContext:_ctx flipped:NO];
    [NSGraphicsContext saveGraphicsState];
    [NSGraphicsContext setCurrentContext:gc];
    [s drawAtPoint:NSMakePoint(px.x, ETFFlipY(px.y + sz.height, _ph)) withAttributes:attrs];
    [NSGraphicsContext restoreGraphicsState];
    CGContextRestoreGState(_ctx);
    _annoDirty = YES;
}

- (void)cancelText {
    if (!_textMode) return;
    _textMode = NO;
    if (_tf) {
        [_tf removeFromSuperview];
        _tf = nil;
        [self.window makeFirstResponder:self];
    }
}

- (void)textCommitted:(id)sender {
    [self commitText];
    [self setNeedsDisplay:YES];
}

- (void)controlTextDidEndEditing:(NSNotification *)obj {
    [self commitText];
    [self setNeedsDisplay:YES];
}

/* ---------------- 结束 ---------------- */

- (void)finishCancel {
    [self cancelText];
    _ok = NO;
    [self endModal];
}

- (void)finishCopy {
    [self commitText];
    CGRect px = [self selPx];
    if (!_hasSel || px.size.width < 2 || px.size.height < 2 || !_ctx) {
        [self finishCancel];
        return;
    }
    CGImageRef full = CGBitmapContextCreateImage(_ctx);
    if (!full) {
        [self finishCancel];
        return;
    }
    CGImageRef crop = CGImageCreateWithImageInRect(full, px);
    CGImageRelease(full);
    if (!crop) {
        [self finishCancel];
        return;
    }
    NSBitmapImageRep *rep = [[NSBitmapImageRep alloc] initWithCGImage:crop];
    CGImageRelease(crop);
    NSData *png = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
    _ok = (png && [png writeToFile:_outPath atomically:YES]) ? YES : NO;
    [self endModal];
}

/* ---------------- 按钮 ---------------- */

- (void)onBtn:(int)id {
    if (id >= kBtnTool0 && id < kBtnTool0 + ETF_TOOL_COUNT) {
        int t = id - kBtnTool0;
        _tool = (_tool == t) ? kToolNone : t; // 再点一次当前工具 = 退出标注
        [self setNeedsDisplay:YES];
        return;
    }
    if (id >= kBtnColor0 && id < kBtnColor0 + ETF_COLOR_COUNT) {
        _colorIndex = id - kBtnColor0;
        [self setNeedsDisplay:YES];
        return;
    }
    switch (id) {
        case kBtnUndo:
            [self doUndo];
            break;
        case kBtnCancel:
            [self finishCancel];
            break;
        case kBtnCopy:
            [self finishCopy];
            break;
        default:
            break;
    }
}

/* ---------------- 鼠标 ---------------- */

- (NSPoint)ptOf:(NSEvent *)e {
    return [self convertPoint:e.locationInWindow fromView:nil];
}

- (void)mouseDown:(NSEvent *)event {
    NSPoint p = [self ptOf:event];

    if (_adjusting) {
        if (event.clickCount >= 2 && _tool == kToolNone && [self inSel:p]) {
            [self finishCopy];
            return;
        }
        // 0) 工具栏
        int bi = [self hitBtn:p];
        if (bi >= 0) {
            [self onBtn:_btns[bi].id];
            return;
        }
        // 1) 控制点 → 缩放
        int h = [self hitHandle:p];
        if (h != kHNone) {
            _mode = kModeResize;
            _handle = h;
            return;
        }
        // 2) 选区内 → 有工具就画，否则整体移动
        if ([self inSel:p]) {
            if (_tool == kToolNone) {
                CGRect s = [self selRect];
                _mode = kModeMove;
                _off = NSMakePoint(p.x - s.origin.x, p.y - s.origin.y);
            } else {
                [self commitText];
                if (_tool == kToolText) {
                    [self beginTextAt:p];
                    return;
                }
                _drawing = YES;
                _as = p;
                _ac = p;
                if (_tool == kToolPen) [_penPts addObject:[NSValue valueWithPoint:p]];
                [self setNeedsDisplay:YES];
            }
            return;
        }
        // 3) 选区外 → 放弃当前选区重新框选
        [self commitText];
        _adjusting = NO;
        _hoverHandle = kHNone;
        _hoverBtn = -1;
        _btnCount = 0;
    }

    _hasSel = YES;
    _dragging = YES;
    _sx = p;
    _cx = p;
    [self setNeedsDisplay:YES];
}

- (void)mouseDragged:(NSEvent *)event {
    NSPoint p = [self ptOf:event];
    if (_dragging) {
        _cx = p;
        [self setNeedsDisplay:YES];
        return;
    }
    if (_mode == kModeResize) {
        CGFloat l = MIN(_sx.x, _cx.x), r = MAX(_sx.x, _cx.x);
        CGFloat t = MIN(_sx.y, _cx.y), b = MAX(_sx.y, _cx.y);
        switch (_handle) {
            case kHNW: l = p.x; t = p.y; break;
            case kHN:  t = p.y; break;
            case kHNE: r = p.x; t = p.y; break;
            case kHE:  r = p.x; break;
            case kHSE: r = p.x; b = p.y; break;
            case kHS:  b = p.y; break;
            case kHSW: l = p.x; b = p.y; break;
            default:   l = p.x; break;
        }
        _sx = NSMakePoint(l, t);
        _cx = NSMakePoint(r, b);
        [self layoutBar];
        [self setNeedsDisplay:YES];
        return;
    }
    if (_mode == kModeMove) {
        CGRect s = [self selRect];
        CGFloat nx = p.x - _off.x, ny = p.y - _off.y;
        nx = MAX(0, MIN(nx, self.bounds.size.width - s.size.width));
        ny = MAX(0, MIN(ny, self.bounds.size.height - s.size.height));
        _sx = NSMakePoint(nx, ny);
        _cx = NSMakePoint(nx + s.size.width, ny + s.size.height);
        [self layoutBar];
        [self setNeedsDisplay:YES];
        return;
    }
    if (_drawing) {
        _ac = p;
        if (_tool == kToolPen) [_penPts addObject:[NSValue valueWithPoint:p]];
        [self setNeedsDisplay:YES];
    }
}

- (void)mouseUp:(NSEvent *)event {
    NSPoint p = [self ptOf:event];
    if (_dragging) {
        _dragging = NO;
        _cx = p;
        CGRect s = [self selRect];
        if (s.size.width >= kMinSel && s.size.height >= kMinSel) {
            _adjusting = YES;
            _hoverBtn = -1;
            [self layoutBar];
            _hoverHandle = [self hitHandle:p];
        } else {
            _hasSel = NO;
        }
        [self setNeedsDisplay:YES];
        return;
    }
    if (_mode != kModeNone) {
        _mode = kModeNone;
        _hoverHandle = [self hitHandle:p];
        _hoverBtn = [self hitBtn:p];
        [self setNeedsDisplay:YES];
        return;
    }
    if (_drawing) {
        _drawing = NO;
        _ac = p;
        [self commitStroke:_as to:_ac];
        [self setNeedsDisplay:YES];
    }
}

- (void)mouseMoved:(NSEvent *)event {
    if (!_adjusting) return;
    NSPoint p = [self ptOf:event];
    int h = [self hitHandle:p];
    int bi = [self hitBtn:p];
    if (bi >= 0) h = kHNone;
    if (h != _hoverHandle || bi != _hoverBtn) {
        _hoverHandle = h;
        _hoverBtn = bi;
        [self setNeedsDisplay:YES];
    }
    if (bi >= 0) {
        [[NSCursor arrowCursor] set];
    } else if (h != kHNone) {
        [[NSCursor crosshairCursor] set];
    } else if ([self inSel:p] && _tool == kToolNone) {
        [[NSCursor openHandCursor] set];
    } else {
        [[NSCursor crosshairCursor] set];
    }
}

- (void)rightMouseDown:(NSEvent *)event {
    [self finishCancel];
}

- (void)keyDown:(NSEvent *)event {
    NSString *ch = event.charactersIgnoringModifiers;
    if (ch.length == 0) {
        [super keyDown:event];
        return;
    }
    unichar c = [ch characterAtIndex:0];
    if (c == 27) { // Esc
        if (_textMode) {
            [self cancelText];
            [self setNeedsDisplay:YES];
        } else {
            [self finishCancel];
        }
        return;
    }
    if (c == 13 || c == 3) { // Enter
        if (!_textMode) [self finishCopy];
        return;
    }
    if ((event.modifierFlags & NSEventModifierFlagCommand) && (c == 'z' || c == 'Z')) {
        [self doUndo];
        return;
    }
    [super keyDown:event];
}

/* ---------------- 绘制 ---------------- */

- (NSImage *)annoImage {
    if (_annoDirty || !_annoNS) {
        CGImageRef full = CGBitmapContextCreateImage(_ctx);
        if (full) {
            _annoNS = [[NSImage alloc] initWithCGImage:full size:self.bounds.size];
            CGImageRelease(full);
        }
        _annoDirty = NO;
    }
    return _annoNS;
}

- (void)drawRect:(NSRect)dirtyRect {
    NSRect b = self.bounds;
    NSImage *img = [self annoImage];
    if (img) {
        [img drawInRect:b];
    } else {
        [[NSColor blackColor] setFill];
        NSRectFill(b);
    }

    // 暗化：选区外压半透明黑
    NSBezierPath *dim = [NSBezierPath bezierPathWithRect:b];
    CGRect sel = [self selRect];
    if (_hasSel) [dim appendBezierPathWithRect:sel];
    [dim setWindingRule:NSWindingRuleEvenOdd];
    [[NSColor colorWithCalibratedWhite:0 alpha:0.5] setFill];
    [dim fill];

    if (!_hasSel) return;

    // 选区边框
    [[NSColor colorWithCalibratedRed:7 / 255.0 green:193 / 255.0 blue:96 / 255.0 alpha:1] setStroke];
    NSBezierPath *bp = [NSBezierPath bezierPathWithRect:NSInsetRect(sel, 0.5, 0.5)];
    bp.lineWidth = 1.5;
    [bp stroke];

    // 尺寸提示：调整态放选区上方外侧
    NSString *label = [NSString stringWithFormat:@"%d × %d",
                                                 (int)(sel.size.width * _scale), (int)(sel.size.height * _scale)];
    NSDictionary *la = @{
        NSFontAttributeName : [NSFont systemFontOfSize:12],
        NSForegroundColorAttributeName : [NSColor colorWithCalibratedWhite:0.92 alpha:1]
    };
    NSSize ls = [label sizeWithAttributes:la];
    CGFloat ly = (_adjusting && sel.origin.y >= 24) ? sel.origin.y - ls.height - 6 : sel.origin.y + 6;
    NSRect lb = NSMakeRect(sel.origin.x + 6, ly, ls.width + 10, ls.height + 4);
    [[NSColor colorWithCalibratedWhite:0.09 alpha:0.85] setFill];
    NSRectFill(lb);
    [label drawAtPoint:NSMakePoint(lb.origin.x + 5, lb.origin.y + 2) withAttributes:la];

    // 笔画预览（画在视图层，不动位图）
    if (_drawing && _tool != kToolNone) {
        const CGFloat *c = kColorRGB[_colorIndex];
        [[NSColor colorWithCalibratedRed:c[0] / 255.0 green:c[1] / 255.0 blue:c[2] / 255.0 alpha:1] setStroke];
        [NSGraphicsContext saveGraphicsState];
        NSRectClip(sel);
        NSBezierPath *pp = [NSBezierPath bezierPath];
        pp.lineWidth = kPenWidth;
        pp.lineCapStyle = NSLineCapStyleRound;
        pp.lineJoinStyle = NSLineJoinStyleRound;
        if (_tool == kToolPen) {
            for (NSUInteger i = 0; i < _penPts.count; i++) {
                NSPoint q = [[_penPts objectAtIndex:i] pointValue];
                if (i == 0) [pp moveToPoint:q];
                else [pp lineToPoint:q];
            }
        } else {
            CGFloat l = MIN(_as.x, _ac.x), r = MAX(_as.x, _ac.x);
            CGFloat t = MIN(_as.y, _ac.y), bt = MAX(_as.y, _ac.y);
            switch (_tool) {
                case kToolLine:
                    [pp moveToPoint:_as];
                    [pp lineToPoint:_ac];
                    break;
                case kToolRect:
                    [pp appendBezierPathWithRect:NSMakeRect(l, t, r - l, bt - t)];
                    break;
                case kToolEllipse:
                    [pp appendBezierPathWithOvalInRect:NSMakeRect(l, t, r - l, bt - t)];
                    break;
                case kToolArrow: {
                    [pp moveToPoint:_as];
                    [pp lineToPoint:_ac];
                    CGFloat ang = atan2(_ac.y - _as.y, _ac.x - _as.x);
                    CGFloat head = 12 + kPenWidth * 3;
                    for (int i = 0; i < 2; i++) {
                        CGFloat d = (i == 0) ? M_PI / 7 : -M_PI / 7;
                        [pp moveToPoint:_ac];
                        [pp lineToPoint:NSMakePoint(_ac.x - head * cos(ang + d), _ac.y - head * sin(ang + d))];
                    }
                    break;
                }
                case kToolMosaic:
                    [pp appendBezierPathWithRect:NSMakeRect(l, t, r - l, bt - t)];
                    pp.lineWidth = 1;
                    break;
                default:
                    break;
            }
        }
        [pp stroke];
        [NSGraphicsContext restoreGraphicsState];
    }

    if (!_adjusting) return;

    // 工具栏
    if (_btnCount > 0) {
        [[NSColor colorWithCalibratedRed:38 / 255.0 green:38 / 255.0 blue:44 / 255.0 alpha:1] setFill];
        NSRectFill(_barRect);

        NSDictionary *ta = @{
            NSFontAttributeName : [NSFont systemFontOfSize:12],
            NSForegroundColorAttributeName : [NSColor colorWithCalibratedWhite:0.92 alpha:1]
        };
        NSDictionary *tw = @{
            NSFontAttributeName : [NSFont systemFontOfSize:12],
            NSForegroundColorAttributeName : [NSColor whiteColor]
        };
        for (int i = 0; i < _btnCount; i++) {
            ETFShotBtn bt = _btns[i];
            if (bt.color >= 0) {
                const CGFloat *c = kColorRGB[bt.color];
                [[NSColor colorWithCalibratedRed:c[0] / 255.0 green:c[1] / 255.0 blue:c[2] / 255.0 alpha:1] setFill];
                NSRectFill(bt.rc);
                if (_colorIndex == bt.color) {
                    [[NSColor whiteColor] setStroke];
                    NSBezierPath *sp = [NSBezierPath bezierPathWithRect:NSInsetRect(bt.rc, -2, -2)];
                    sp.lineWidth = 2;
                    [sp stroke];
                }
                continue;
            }
            BOOL isTool = bt.id >= kBtnTool0 && bt.id < kBtnTool0 + ETF_TOOL_COUNT;
            BOOL active = isTool && _tool == bt.id - kBtnTool0;
            if (active) {
                [[NSColor colorWithCalibratedRed:64 / 255.0 green:132 / 255.0 blue:240 / 255.0 alpha:1] setFill];
                NSRectFill(bt.rc);
            } else if (i == _hoverBtn) {
                [[NSColor colorWithCalibratedRed:66 / 255.0 green:66 / 255.0 blue:74 / 255.0 alpha:1] setFill];
                NSRectFill(bt.rc);
            } else if (bt.id == kBtnCopy) {
                [[NSColor colorWithCalibratedRed:7 / 255.0 green:193 / 255.0 blue:96 / 255.0 alpha:1] setFill];
                NSRectFill(bt.rc);
            } else if (bt.id == kBtnCancel) {
                [[NSColor colorWithCalibratedRed:120 / 255.0 green:72 / 255.0 blue:72 / 255.0 alpha:1] setFill];
                NSRectFill(bt.rc);
            }
            NSString *label = (bt.id == kBtnUndo) ? @"撤销"
                              : (bt.id == kBtnCancel) ? @"取消"
                              : (bt.id == kBtnCopy) ? @"复制"
                                                    : kToolLabels[bt.id - kBtnTool0];
            NSDictionary *at = (bt.id == kBtnCopy || bt.id == kBtnCancel) ? tw : ta;
            NSSize ts = [label sizeWithAttributes:at];
            [label drawAtPoint:NSMakePoint(bt.rc.origin.x + (bt.rc.size.width - ts.width) / 2,
                                           bt.rc.origin.y + (bt.rc.size.height - ts.height) / 2)
                withAttributes:at];
        }
    }

    // 8 个控制点：白底绿芯，悬停/拖动中的放大
    for (int i = 0; i < 8; i++) {
        NSPoint h = [self handlesAt:i];
        CGFloat half = (i == _hoverHandle || (_mode == kModeResize && i == _handle)) ? 6 : 4;
        NSRect outer = NSMakeRect(h.x - half, h.y - half, half * 2 + 1, half * 2 + 1);
        [[NSColor whiteColor] setFill];
        NSRectFill(outer);
        [[NSColor colorWithCalibratedRed:7 / 255.0 green:193 / 255.0 blue:96 / 255.0 alpha:1] setFill];
        NSRectFill(NSInsetRect(outer, 1, 1));
    }
}

/* ---------------- 运行 ---------------- */

- (BOOL)run {
    NSWindow *win = self.window;
    [win makeKeyAndOrderFront:nil];
    [win makeFirstResponder:self];
    [NSApp activateIgnoringOtherApps:YES];
    [[NSCursor crosshairCursor] set];
    // 必须用 AppKit 的 modal 循环：手写 nextEvent 循环不会触发显示刷新，
    // 窗口能收事件但完全不绘制（实测 overlay 不可见）。
    [NSApp runModalForWindow:win];
    return _ok;
}

- (void)endModal {
    if (!_finished) {
        _finished = YES;
    }
    [NSApp stopModal];
}

@end

/* ---------------- C 入口 ---------------- */



static int ETFShotRunOnMain(NSString *bgPath, NSString *outPath) {
    NSScreen *scr = [NSScreen mainScreen];
    if (!scr) return 0;
    NSRect frame = [scr frame];

    NSWindow *win = [[NSWindow alloc] initWithContentRect:frame
                                                styleMask:NSWindowStyleMaskBorderless
                                                  backing:NSBackingStoreBuffered
                                                    defer:NO];
    [win setLevel:NSScreenSaverWindowLevel];
    [win setOpaque:YES];
    [win setBackgroundColor:[NSColor blackColor]];
    [win setHasShadow:NO];
    [win setReleasedWhenClosed:NO];
    [win setIgnoresMouseEvents:NO];
    [win setAcceptsMouseMovedEvents:YES];
    [win setHidesOnDeactivate:NO];
    [win setCollectionBehavior:NSWindowCollectionBehaviorCanJoinAllSpaces |
                               NSWindowCollectionBehaviorFullScreenAuxiliary];

    ETFShotView *view = [[ETFShotView alloc] initWithFrame:NSMakeRect(0, 0, frame.size.width, frame.size.height)
                                                   bgPath:bgPath
                                                  outPath:outPath];
    if (!view) {
        [win close];
        return 0;
    }
    [win setContentView:view];
    BOOL ok = [view run];
    [win orderOut:nil];
    [win close];
    return ok ? 1 : 0;
}

int etfShotOverlayRun(const char *bgPath, const char *outPath) {
    if (!bgPath || !outPath) return 0;
    NSString *bg = [NSString stringWithUTF8String:bgPath];
    NSString *out = [NSString stringWithUTF8String:outPath];
    if (!bg || !out) return 0;

    if ([NSThread isMainThread]) {
        return ETFShotRunOnMain(bg, out);
    }
    __block int result = 0;
    dispatch_sync(dispatch_get_main_queue(), ^{
      result = ETFShotRunOnMain(bg, out);
    });
    return result;
}
