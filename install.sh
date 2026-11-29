#!/bin/sh
# Temporary bootstrap only. This preview requires root to register a service.
set -eu

if [ "$(id -u)" != "0" ]; then
  echo '请使用 root 运行；Debian 普通用户可在管道末尾使用 sudo sh。' >&2
  exit 1
fi
if [ "$(uname -s)" != Linux ]; then
  echo '仅支持 Linux。' >&2; exit 1
fi
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo '不支持的 CPU 架构；仅支持 x86-64 和 ARM64。' >&2; exit 1 ;;
esac
for tool in mktemp sha256sum awk chmod; do
  if ! command -v "$tool" >/dev/null 2>&1; then echo "缺少必要工具: $tool" >&2; exit 1; fi
done
if command -v wget >/dev/null 2>&1; then
  download() { wget -q -O "$2" "$1"; }
elif command -v curl >/dev/null 2>&1; then
  download() { curl -fsSL -o "$2" "$1"; }
else
  echo '需要 wget 或 curl 以及有效的系统 CA 证书。' >&2; exit 1
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/djhaibao-setup.XXXXXXXX") || { echo '无法创建临时目录。' >&2; exit 1; }
trap 'rm -rf "$work"' 0
trap 'exit 130' 1 2 15
base='https://github.com/wofagh/djhaibao/releases/download/preview'
asset="djhaibao-linux-$arch"
echo "正在下载 $arch 测试版安装器…"
if ! download "$base/SHA256SUMS" "$work/SHA256SUMS" || ! download "$base/$asset" "$work/$asset"; then
  echo '下载失败：请检查网络、系统 CA 证书以及 GitHub 预览版是否已发布。' >&2; exit 1
fi
expected=$(awk -v name="$asset" '$2 == name { print $1 }' "$work/SHA256SUMS")
actual=$(sha256sum "$work/$asset" | awk '{ print $1 }')
if [ "${#expected}" -ne 64 ] || [ "$expected" != "$actual" ]; then
  echo '安装器 SHA-256 校验失败，已中止。' >&2; exit 1
fi
chmod 700 "$work/$asset"
echo '校验通过，正在启动临时网页安装向导。'
"$work/$asset" setup
