#!/bin/sh
# etf 跨平台 GUI（Fyne 版）构建：在 macOS / Linux 本机执行
# 前提: 已安装 Go 1.22+ 和 C 编译器（mac: xcode-select --install; linux: gcc + libgl1-mesa-dev xorg-dev）
# 用法: sudo bash build.sh    构建并安装到 /usr/local/bin/etf-gui
set -e
cd "$(dirname "$0")"   # 进入 src 目录（含 go.mod/core/gui-fyne）

echo "== etf GUI (Fyne) 构建 =="
if ! command -v go >/dev/null 2>&1; then
  echo "错误: 未安装 Go，请先安装 https://go.dev/dl/"
  exit 1
fi

echo "-- 编译（首次需联网下载依赖，约几分钟）--"
CGO_ENABLED=1 go build -trimpath -ldflags "-s -w" -o etf-gui ./gui-fyne

if [ "$(id -u)" = "0" ]; then
  mkdir -p /usr/local/bin
  install -m 755 etf-gui /usr/local/bin/etf-gui
  echo "安装完成: /usr/local/bin/etf-gui"
  echo "运行: sudo etf-gui   （需要 root 创建虚拟网卡）"
else
  echo "构建完成: $(pwd)/etf-gui"
  echo "运行: sudo ./etf-gui"
fi
