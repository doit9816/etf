#ifndef ETF_SHOT_OVERLAY_DARWIN_H
#define ETF_SHOT_OVERLAY_DARWIN_H

#ifdef __cplusplus
extern "C" {
#endif

// 微信式截图 overlay（必须在主线程外调用，内部 dispatch 到主线程）。
// bgPath : 已抓好的全屏 PNG（overlay 的背景图）
// outPath: 用户点「复制」后，选区（含量标注）写出的 PNG
// 返回 1 = 已出图；0 = 用户取消。
int etfShotOverlayRun(const char *bgPath, const char *outPath);

#ifdef __cplusplus
}
#endif

#endif
