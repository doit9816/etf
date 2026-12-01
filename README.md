# etf

跨网络文件互传 + 磁盘共享工具。两端填同一个「文件接收码」即可组网，之后可以拖文件互传、
把本机目录发布成 WebDAV 网络磁盘、或者挂载对方的目录成本地盘符；Windows 版还带截屏贴图。

## 目录结构

```
main.go              CLI 入口（send / receive / share / mount / status …）
share.go             share / mount 子命令
core/                组网与传输核心：网络、传输、共享、挂载、系统调用封装
gui/                 Windows 图形界面（lxn/walk，含截屏贴图模块）
gui-fyne/            macOS / Linux 图形界面（Fyne）
build.ps1            Windows 一键打包（混淆编译 + 组装五平台包 + zip + NSIS 安装包）
build-mac.sh         macOS 构建脚本
installer.nsi        NSIS 安装包脚本
使用说明.txt          面向用户的完整使用文档
```

## 构建

Windows（需 Go 1.22+，可选 garble 混淆）：

```powershell
powershell -File build.ps1            # 全量打包
powershell -File build.ps1 -SkipObf   # 跳过混淆，调试用
```

产物在 `dist/`：五平台 zip、`etf快传安装包.exe`、macOS/Linux 一键安装脚本。

macOS / Linux 图形界面：

```bash
cd gui-fyne && go build -o etf-gui .
```

## 注意

- 组网依赖 EasyTier 内核（`etfnet.dll` / `etfnet-core`），体积较大，未纳入版本库；
  构建前请按 `build.ps1` 中的路径放入 `build/` 与工程根目录。
- 接收码只决定「房间」，秘钥内置默认值，两端一致即可互通。
- Windows 端 GUI 建议以管理员身份运行（创建虚拟网卡需要权限）。

## 许可

内部项目，未声明开源协议。
