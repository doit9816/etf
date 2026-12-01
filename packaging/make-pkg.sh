#!/bin/sh
# 生成 macOS 双击安装包（.pkg）
# 用法: sh packaging/make-pkg.sh <payload目录> <输出.pkg> [版本号]
#   payload 目录需含: etf etf-gui etfnet-core etfnet-cli
# 产物双击后用系统「安装器」装到 /usr/local/bin，自带 etf-uninstall 卸载入口。
set -eu

if [ "$#" -lt 2 ]; then
  echo "用法: $0 <payload目录> <输出.pkg> [版本号]" >&2
  exit 2
fi

PAYLOAD=$1
OUT=$2
VER=${3:-1.0.0}
IDENT="com.doit9816.etf"

if ! command -v pkgbuild >/dev/null 2>&1; then
  echo "错误: 找不到 pkgbuild（需 macOS + Xcode 命令行工具）" >&2
  exit 1
fi
for f in etf etf-gui etfnet-core etfnet-cli; do
  [ -f "$PAYLOAD/$f" ] || { echo "错误: payload 缺少 $f" >&2; exit 1; }
done

WORK=$(mktemp -d "${TMPDIR:-/tmp}/etf-pkg.XXXXXX")
trap 'rm -rf "$WORK"' EXIT INT TERM

# 复制 payload 并修正可执行位（pkg 会把权限一起装进去）
mkdir -p "$WORK/root"
cp "$PAYLOAD"/etf "$PAYLOAD"/etf-gui "$PAYLOAD"/etfnet-core "$PAYLOAD"/etfnet-cli "$WORK/root/"
chmod 755 "$WORK/root/"*

# 安装后脚本：补执行位 + 生成卸载入口
mkdir -p "$WORK/scripts"
cat > "$WORK/scripts/postinstall" <<EOF
#!/bin/sh
set -e
B=/usr/local/bin
chmod 755 \$B/etf \$B/etf-gui \$B/etfnet-core \$B/etfnet-cli 2>/dev/null || true
cat > \$B/etf-uninstall <<'UNINSTALL'
#!/bin/sh
rm -f /usr/local/bin/etf /usr/local/bin/etf-gui /usr/local/bin/etfnet-core \\
      /usr/local/bin/etfnet-cli /usr/local/bin/etf-uninstall
/usr/sbin/pkgutil --forget $IDENT >/dev/null 2>&1 || true
echo "etf 快传已卸载"
UNINSTALL
chmod 755 \$B/etf-uninstall
echo "etf 快传 安装完成：/usr/local/bin"
echo "卸载：在终端执行 etf-uninstall"
exit 0
EOF
chmod 755 "$WORK/scripts/postinstall"

mkdir -p "$(dirname "$OUT")"
pkgbuild \
  --root "$WORK/root" \
  --identifier "$IDENT" \
  --version "$VER" \
  --install-location /usr/local/bin \
  --scripts "$WORK/scripts" \
  "$OUT"

ls -lh "$OUT"
echo "OK $OUT"
