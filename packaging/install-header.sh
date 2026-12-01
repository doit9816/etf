#!/bin/sh
# etf 快传 一键安装脚本（内含主程序与网络核心，解压即装）
# 用法: sudo bash 本文件名.sh
set -e
OS=__OS__
ARCH=__ARCH__
echo "== etf 快传 一键安装 ($OS/$ARCH) =="
if [ "$(id -u)" != "0" ]; then
  echo "错误: 请用 sudo 运行（需要 root 创建虚拟网卡）"
  exit 1
fi
SKIP=$(awk '/^__PAYLOAD_BELOW__$/{print NR+1; exit}' "$0")
TMP=$(mktemp -d /tmp/etf-install.XXXXXX)
tail -n +"$SKIP" "$0" | tar -xzf - -C "$TMP"
mkdir -p /usr/local/bin
for f in etf etf-gui etfnet-core etfnet-cli; do
  [ -f "$TMP/$f" ] || continue
  chmod 755 "$TMP/$f"
  mv "$TMP/$f" /usr/local/bin/
done
rm -rf "$TMP"
printf '#!/bin/sh\nrm -f /usr/local/bin/etf /usr/local/bin/etf-gui /usr/local/bin/etfnet-core /usr/local/bin/etfnet-cli /usr/local/bin/etf-uninstall\necho "etf 已卸载"\n' > /usr/local/bin/etf-uninstall
chmod 755 /usr/local/bin/etf-uninstall
echo "安装完成（/usr/local/bin）"
echo "用法示例:"
echo "  etf receive --name myteam --secret abc123              # 接收端"
echo "  etf send --name myteam --secret abc123 -to 对端地址 文件.zip   # 发送端"
echo "  etf probe                                              # 线路测速"
echo "图形界面: 命令行运行 sudo etf-gui（GUI 内只需填「文件接收码」即可收发文件）"
echo "卸载: etf-uninstall"
exit 0
__PAYLOAD_BELOW__
