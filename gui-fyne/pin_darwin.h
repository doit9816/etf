#ifndef ETF_PIN_DARWIN_H
#define ETF_PIN_DARWIN_H

#ifdef __cplusplus
extern "C" {
#endif

// 贴一张图到屏幕（无边框、置顶、可拖动、滚轮缩放、双击关闭）
void etfPinCreate(const char *path, int x, int y, double scale);

// 隐藏/显示全部贴图：hide=1 隐藏，hide=0 显示
void etfPinHideAll(int hide);

// 关闭全部贴图
void etfPinCloseAll(void);

// 注册全局热键（Carbon），成功返回 0
// id: 0~7；keyCode: Carbon 虚拟键码；mods: cmdKey/shiftKey/optionKey/controlKey
int etfHotkeyRegister(int id, unsigned int keyCode, unsigned int mods);

// 注销所有热键
void etfHotkeyUnregisterAll(void);

// 设置热键按下时的回调（由 Go 侧注入）
void etfHotkeySetHandler(void (*fn)(int));

// 安装 Go 侧导出的回调（内部引用 goHotkeyDispatch 符号）
void etfHotkeyInstallHandler(void);

// 屏幕录制权限：1=已授权 0=未授权
int etfHasScreenPermission(void);

// 主动申请屏幕录制权限（系统会弹一次授权提示）
void etfRequestScreenPermission(void);

#ifdef __cplusplus
}
#endif

#endif
