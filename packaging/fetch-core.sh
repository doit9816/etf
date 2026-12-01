#!/bin/sh
# fetch-core.sh - 从 EasyTier 官方 release 下载网络内核并改名为 etfnet-core / etfnet-cli
# 用法: sh fetch-core.sh <macos|linux|windows> <x86_64|aarch64> <版本号如 v2.6.4> <输出目录>
set -eu

OS=$1
ARCH=$2
VER=$3
OUT=${4:-.}

URL="https://github.com/EasyTier/EasyTier/releases/download/${VER}/easytier-${OS}-${ARCH}-${VER}.zip"
echo "下载内核: $URL"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

if ! curl -fsSL --retry 3 --retry-delay 2 -o "$TMP/core.zip" "$URL"; then
  echo "错误: 下载失败（检查版本号 ${VER} 与架构 ${ARCH}）" >&2
  exit 1
fi

mkdir -p "$TMP/x"
if ! unzip -q -o "$TMP/core.zip" -d "$TMP/x"; then
  echo "错误: 解压失败" >&2
  exit 1
fi

CORE=$(find "$TMP/x" -type f -name 'easytier-core*' | head -1)
CLI=$(find "$TMP/x" -type f -name 'easytier-cli*' | head -1)
if [ -z "$CORE" ] || [ -z "$CLI" ]; then
  echo "错误: 压缩包里找不到 easytier-core / easytier-cli" >&2
  ls -R "$TMP/x" >&2
  exit 1
fi

mkdir -p "$OUT"
cp "$CORE" "$OUT/etfnet-core"
cp "$CLI" "$OUT/etfnet-cli"
chmod 755 "$OUT/etfnet-core" "$OUT/etfnet-cli"
echo "内核就绪:"
ls -lh "$OUT/etfnet-core" "$OUT/etfnet-cli"
