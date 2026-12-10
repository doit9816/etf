#!/bin/sh
# 生成 macOS 双击安装包（.pkg）：装一个标准 .app 到「应用程序」，带图标、可双击启动
# 用法: sh packaging/make-pkg.sh <payload目录> <输出.pkg> [版本号]
#   payload 目录需含: etf etf-gui etfnet-core etfnet-cli
# 产物双击后用系统「安装器」装到 /Applications/etf 快传.app，
# 同时在 /usr/local/bin 建命令行快捷入口，自带 etf-uninstall 卸载入口。
set -eu

if [ "$#" -lt 2 ]; then
  echo "用法: $0 <payload目录> <输出.pkg> [版本号]" >&2
  exit 2
fi

PAYLOAD=$1
OUT=$2
VER=${3:-1.0.0}
IDENT="com.doit9816.etf"
APPNAME="etf 快传.app"
HERE=$(cd "$(dirname "$0")" && pwd)

if ! command -v pkgbuild >/dev/null 2>&1; then
  echo "错误: 找不到 pkgbuild（需 macOS + Xcode 命令行工具）" >&2
  exit 1
fi
for f in etf etf-gui etfnet-core etfnet-cli; do
  [ -f "$PAYLOAD/$f" ] || { echo "错误: payload 缺少 $f" >&2; exit 1; }
done
[ -f "$HERE/etf.icns" ] || { echo "错误: 缺少图标 $HERE/etf.icns" >&2; exit 1; }

WORK=$(mktemp -d "${TMPDIR:-/tmp}/etf-pkg.XXXXXX")
trap 'rm -rf "$WORK"' EXIT INT TERM

APP="$WORK/root/$APPNAME"
MACOS="$APP/Contents/MacOS"
RES="$APP/Contents/Resources"
mkdir -p "$MACOS" "$RES"

# 主程序、GUI、网络核心都放进 .app（findBundledBin 从可执行文件同目录找核心）
cp "$PAYLOAD/etf" "$PAYLOAD/etf-gui" "$PAYLOAD/etfnet-core" "$PAYLOAD/etfnet-cli" "$MACOS/"
chmod 755 "$MACOS/"*

# 图标
cp "$HERE/etf.icns" "$RES/etf.icns"

# Info.plist
cat > "$APP/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key><string>etf 快传</string>
	<key>CFBundleDisplayName</key><string>etf 快传</string>
	<key>CFBundleExecutable</key><string>launch</string>
	<key>CFBundleIdentifier</key><string>$IDENT</string>
	<key>CFBundleIconFile</key><string>etf.icns</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleVersion</key><string>$VER</string>
	<key>CFBundleShortVersionString</key><string>$VER</string>
	<key>LSMinimumSystemVersion</key><string>10.13</string>
	<key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
EOF

# 启动器：
#  - GUI 一律以当前登录用户身份运行。macOS 的 TCC 权限（屏幕录制、读取受
#    保护目录、Finder 侧边栏显示）都按登录用户计算，root 进程会被系统静默
#    拒绝——此前冷启动把 GUI 提权成 root，导致录屏黑屏、共享目录读不到
#    （对端挂载报「找不到网络路径」）、挂载卷不进侧边栏，全部同源。
#  - 创建虚拟网卡需要 root：GUI 在组网时弹一次系统授权，由 root 常驻组网
#    核心（launchd 托管 com.doit9816.etf.core），之后 GUI 重启直接复用，
#    无需再输密码。
cat > "$MACOS/launch" <<'LAUNCH'
#!/bin/sh
DIR="$(cd "$(dirname "$0")" && pwd)"
H="$HOME"

# sudo 场景维持旧行为（开发者/CLI 用户明确提权时按 root 跑）
if [ "$(id -u)" -eq 0 ]; then
  exec "$DIR/etf-gui"
fi

exec env HOME="$H" "$DIR/etf-gui"
LAUNCH
chmod 755 "$MACOS/launch"

# ad-hoc 代码签名：macOS 15 要求 app 有有效代码身份，否则「屏幕录制」等
# TCC 权限请求会被系统静默忽略——不弹授权框、应用也不进系统设置列表。
# 无 Apple Developer 证书时 ad-hop(-s -) 是唯一选择，权限需用户手动授权一次。
#
# 关键：顶层 app 必须再单独重签一次，把 designated requirement 写成只绑定
# identifier、不绑定 cdhash。默认的 ad-hoc requirement 是 `cdhash H"..."`，
# 而 cdhash 每次构建都变——macOS TCC 记录里存的就是授权那一刻的 csreq，
# 升级 app 后 cdhash 对不上，CGPreflightScreenCaptureAccess() 恒返回 false，
# 表现为「系统设置里权限明明开着，每次点截图还是提示需要授权」。
if command -v codesign >/dev/null 2>&1; then
  codesign --force --deep --sign - "$APP" 2>/dev/null || echo "警告: ad-hoc 签名失败，权限弹窗可能不出现"
  codesign --force --sign - --identifier "$IDENT" \
    --requirements "=designated => identifier \"$IDENT\"" "$APP" 2>/dev/null \
    || echo "警告: identifier 绑定签名失败，升级后 TCC 权限可能失效"
fi

# 安装后脚本：命令行入口 + 卸载脚本
mkdir -p "$WORK/scripts"
cat > "$WORK/scripts/postinstall" <<EOF
#!/bin/sh
set -e
APP="/Applications/$APPNAME"
M="\$APP/Contents/MacOS"
B=/usr/local/bin
chmod 755 "\$M/launch" "\$M/etf" "\$M/etf-gui" "\$M/etfnet-core" "\$M/etfnet-cli" 2>/dev/null || true
mkdir -p "\$B"
for f in etf etf-gui etfnet-core etfnet-cli; do
  rm -f "\$B/\$f"
  ln -sf "\$M/\$f" "\$B/\$f"
done
cat > "\$B/etf-uninstall" <<'UNINSTALL'
#!/bin/sh
rm -rf "/Applications/$APPNAME"
rm -f /usr/local/bin/etf /usr/local/bin/etf-gui /usr/local/bin/etfnet-core /usr/local/bin/etfnet-cli /usr/local/bin/etf-uninstall
/usr/sbin/pkgutil --forget $IDENT >/dev/null 2>&1 || true
echo "etf 快传已卸载"
UNINSTALL
chmod 755 "\$B/etf-uninstall"
echo "etf 快传安装完成：在「应用程序」里双击「etf 快传」图标即可启动"
exit 0
EOF
chmod 755 "$WORK/scripts/postinstall"

mkdir -p "$(dirname "$OUT")"
pkgbuild \
  --root "$WORK/root" \
  --identifier "$IDENT" \
  --version "$VER" \
  --install-location /Applications \
  --scripts "$WORK/scripts" \
  "$OUT"

ls -lh "$OUT"
echo "OK $OUT"
