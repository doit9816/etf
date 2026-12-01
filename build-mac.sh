#!/bin/bash
# build-mac.sh - 在 macOS 上构建 etf（DLL 进程内组网版）
# 前置：安装 Rust(rustup) 和 Go，Xcode Command Line Tools
set -e
cd "$(dirname "$0")"

echo "==> 1/3 编译 easytier_ffi.dylib（首次约 10 分钟）"
cargo build -p easytier-ffi --release --no-default-features --features c-abi
cp -f easytier-src/target/release/libeasytier_ffi.dylib ./easytier_ffi.dylib

echo "==> 2/3 编译 etf（cgo + dlopen）"
go build -o etf . 

echo "==> 完成。运行: sudo ./etf receive --name 网名 --secret 密码"
echo "    部署文件: etf + easytier_ffi.dylib（macOS 用系统 utun，无需额外驱动）"
