#!/bin/sh
# 生成 Linux 双击安装包（.deb / .rpm）
# 用法: sh packaging/make-linux-pkg.sh <payload目录> <输出前缀> <amd64|arm64> [版本号]
#   payload 目录需含: etf etf-gui etfnet-core etfnet-cli
# 产物:
#   <前缀>_<版本>_<架构>.deb   Ubuntu/Debian 双击安装
#   <前缀>-<版本>.<rpm架构>.rpm  Fedora/RHEL 双击安装（需 alien，缺失则跳过）
set -eu

if [ "$#" -lt 3 ]; then
  echo "用法: $0 <payload目录> <输出前缀> <amd64|arm64> [版本号]" >&2
  exit 2
fi

PAYLOAD=$1
PREFIX=$2
DEBARCH=$3
VER=${4:-1.0.0}
case "$DEBARCH" in
  amd64) RPMARCH=x86_64 ;;
  arm64) RPMARCH=aarch64 ;;
  *) echo "错误: 架构只支持 amd64/arm64" >&2; exit 2 ;;
esac

for f in etf etf-gui etfnet-core etfnet-cli; do
  [ -f "$PAYLOAD/$f" ] || { echo "错误: payload 缺少 $f" >&2; exit 1; }
done
command -v dpkg-deb >/dev/null 2>&1 || { echo "错误: 找不到 dpkg-deb" >&2; exit 1; }

WORK=$(mktemp -d "${TMPDIR:-/tmp}/etf-deb.XXXXXX")
trap 'rm -rf "$WORK"' EXIT INT TERM
mkdir -p "$WORK/DEBIAN" "$WORK/usr/local/bin" "$WORK/usr/share/applications" "$WORK/etc/etf"
for f in etf etf-gui etfnet-core etfnet-cli; do
  cp "$PAYLOAD/$f" "$WORK/usr/local/bin/$f"
  chmod 755 "$WORK/usr/local/bin/$f"
done

# 卸载入口：deb 用 dpkg -r，rpm 用 rpm -e；两者都可用
cat > "$WORK/usr/local/bin/etf-uninstall" <<'EOF'
#!/bin/sh
if command -v dpkg >/dev/null 2>&1 && dpkg -s etf >/dev/null 2>&1; then
  dpkg -r etf
elif command -v rpm >/dev/null 2>&1 && rpm -q etf >/dev/null 2>&1; then
  rpm -e etf
else
  rm -f /usr/local/bin/etf /usr/local/bin/etf-gui /usr/local/bin/etfnet-core \
        /usr/local/bin/etfnet-cli /usr/local/bin/etf-uninstall \
        /usr/share/pixmaps/etf.png /usr/share/applications/etf.desktop
  echo "etf 快传已卸载"
fi
EOF
chmod 755 "$WORK/usr/local/bin/etf-uninstall"

# 桌面启动项：GUI 需要 root 建虚拟网卡，用 pkexec 提权（弹系统密码框）
install -Dm644 "$(dirname "$0")/../core/desktop/brand.png" "$WORK/usr/share/pixmaps/etf.png"
cat > "$WORK/usr/share/applications/etf.desktop" <<'EOF'
[Desktop Entry]
Type=Application
Name=etf 快传
Icon=etf
Comment=跨网络文件互传与磁盘共享
Exec=pkexec /usr/local/bin/etf-gui
Terminal=false
Categories=Network;Utility;
EOF
chmod 644 "$WORK/usr/share/applications/etf.desktop"

# 控制文件
cat > "$WORK/DEBIAN/control" <<EOF
Package: etf
Version: $VER
Section: utils
Priority: optional
Architecture: $DEBARCH
Maintainer: etf <doit9816@users.noreply.github.com>
Description: etf 快传 - 跨网络文件互传与磁盘共享
 内置图形界面、组网内核与命令行工具。
 安装后从应用菜单启动「etf 快传」，或在终端运行 sudo etf-gui。
 卸载：终端执行 etf-uninstall。
EOF

# postrm：dpkg 卸载后清掉 postinst 之外的入口（etf-uninstall 本身在包内，dpkg 会删）
cat > "$WORK/DEBIAN/postrm" <<'EOF'
#!/bin/sh
if [ "$1" = "remove" ] || [ "$1" = "purge" ]; then
  rm -f /usr/share/applications/etf.desktop
fi
exit 0
EOF
chmod 755 "$WORK/DEBIAN/postrm"

DEBOUT="${PREFIX}_${VER}_${DEBARCH}.deb"
dpkg-deb --root-owner-group --build "$WORK" "$DEBOUT"
ls -lh "$DEBOUT"
echo "OK $DEBOUT"

# rpm 由 alien 转换（CI 上 apt install alien）；rpm 是加分项，
# 任何失败都不应影响已生成的 .deb，所以整段包在子 shell 里容错。
(
  set -e
  command -v alien >/dev/null 2>&1 || { echo "提示: 未安装 alien，跳过 .rpm"; exit 0; }
  D=$(dirname "$DEBOUT")
  BASE=$(basename "$PREFIX")
  ( cd "$D" && fakeroot alien --to-rpm "$(basename "$DEBOUT")" >/dev/null 2>&1 ) || \
  ( cd "$D" && alien --to-rpm "$(basename "$DEBOUT")" >/dev/null 2>&1 ) || { echo "提示: alien 转换失败，跳过 .rpm"; exit 0; }
  found=0
  for r in "$D"/etf-*.rpm; do
    [ -f "$r" ] || continue
    found=1
    final="$D/${BASE}-${VER}.${RPMARCH}.rpm"
    [ "$r" = "$final" ] || mv -f "$r" "$final"
    ls -lh "$final"
    echo "OK $final"
  done
  [ "$found" = "1" ] || echo "提示: alien 未产出 rpm，跳过"
) || echo "提示: rpm 生成环节出错，.deb 不受影响"

