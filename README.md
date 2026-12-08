# etf 快传

[![build](https://github.com/doit9816/etf/actions/workflows/build.yml/badge.svg)](https://github.com/doit9816/etf/actions/workflows/build.yml)

跨网络文件互传 + 磁盘共享工具。两端填同一个「文件接收码」即可组网，之后可以拖文件互传、
把本机目录发布成 WebDAV 网络磁盘、或者挂载对方的目录成本地盘符；Windows 版还带截屏贴图，
Windows / macOS 版支持剪贴板文字与图片多设备同步。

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
packaging/           CI 与本地共用的打包素材（跨平台 GUI 构建脚本、安装脚本头、内核下载）
third_party/windows/ Windows 运行必需的内核 DLL（etfnet.dll / wintun.dll）
.github/workflows/   GitHub Actions 自动构建
使用说明.txt          面向用户的完整使用文档
```

## 自动构建（GitHub Actions）

`main` 分支每次推送都会自动构建五个平台，产物在 Actions 页面的 Artifacts 里。

打 tag 会自动创建 Release 并上传全部产物：

```bash
git tag v1.0.0
git push origin v1.0.0
```

也可以到 Actions 页面点 **Run workflow** 手动触发（只出 Artifacts，不发 Release）。

| 产物 | 说明 |
|---|---|
| `etf-windows-amd64.zip` / `etf-windows-setup.exe` | Windows 免安装包 / 一键安装包（NSIS） |
| `etf-darwin-arm64.zip` / `etf-darwin-amd64.zip` | macOS 含图形界面 |
| `etf-linux-amd64.zip` / `etf-linux-arm64.zip` | Linux 含图形界面 |
| `etf-<平台>-install.sh` | macOS / Linux 自解压安装脚本 |

## 本地构建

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

- 组网依赖 EasyTier 内核：Windows 用 `etfnet.dll`（已放在 `third_party/windows/`，入库保证 CI 能出完整包）；
  macOS / Linux 的 `etfnet-core`、`etfnet-cli` 体积较大不入库，由 `packaging/fetch-core.sh`
  在构建时从 [EasyTier 官方 release](https://github.com/EasyTier/EasyTier/releases) 下载并改名。
  本地打包前若 `build/core264/` 为空，同样可先跑一次这个脚本。
- 接收码只决定「房间」，秘钥内置默认值，两端一致即可互通。
- 剪贴板同步当前支持 Windows / macOS（文字 + 图片），Linux 版暂未接入。
- Windows 端 GUI 建议以管理员身份运行（创建虚拟网卡需要权限）。
- macOS 首次截屏需在「系统设置 → 隐私与安全性 → 屏幕录制」里勾选 etf-gui 并重启程序。

## 许可

内部项目，未声明开源协议。
