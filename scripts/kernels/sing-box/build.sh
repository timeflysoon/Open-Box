#!/bin/sh
# Static pure-Go build of the patched kernel with the Open-Box feature set. Does not deploy or publish.
set -eu

hotfix_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$hotfix_dir/versions.sh"
export SINGBOX_SOURCE_SHA256 SINGBOX_BUILD_TAGS
hotfix_arch=${1:-amd64}
case "$hotfix_arch" in amd64|arm64) ;; *) echo 'Expected amd64 or arm64' >&2; exit 2 ;; esac
hotfix_output=${2:-"$hotfix_dir/../../.build-cache/tcp-dns-hotfix"}
mkdir -p "$hotfix_output"
hotfix_output=$(CDPATH= cd -- "$hotfix_output" && pwd)
hotfix_go=${OPENBOX_GO_BINARY:-go}
hotfix_version=$SINGBOX_VERSION

# 下载上游、核对哈希、按固定顺序打补丁、放回新增文件和补丁回归测试、给 sing 打补丁——所有目标(路由器 / 客户端)共用
. "$hotfix_dir/prepare-source.sh"

# Feature set = SINGBOX_BUILD_TAGS in versions.sh (what the panel can generate). No Naive/Cronet, so no
# CGO and no C toolchain: a pure-Go build is already fully static and runs on musl and glibc alike.
hotfix_tags=$SINGBOX_BUILD_TAGS
hotfix_run_patch_tests
# common/openbox 的 nftables / 连接跟踪那半只在 Linux 下编译:本机测试跑的是另一半,这里再按目标平台 vet 一遍
CGO_ENABLED=0 GOOS=linux GOARCH="$hotfix_arch" "$hotfix_go" vet -tags "$hotfix_tags" ./common/openbox ./dns ./experimental/clashapi ./protocol/tun ./adapter/outbound ./adapter/endpoint ./common/dialer ./common/urltest ./protocol/hysteria2 ./protocol/tuic ./protocol/anytls ./protocol/wireguard ./transport/wireguard
hotfix_bundle="$hotfix_output/sing-box-$hotfix_version-linux-$hotfix_arch-musl"
mkdir -p "$hotfix_bundle"
hotfix_binary="$hotfix_bundle/sing-box"
CGO_ENABLED=0 GOOS=linux GOARCH="$hotfix_arch" GOMAXPROCS=2 \
  "$hotfix_go" build -p 2 -trimpath -tags "$hotfix_tags" \
  -ldflags "$hotfix_ldflags" \
  -o "$hotfix_binary.tmp" ./cmd/sing-box
python3 "$hotfix_dir/../dt-needed.py" --assert-static "$hotfix_binary.tmp"
mv "$hotfix_binary.tmp" "$hotfix_binary"
cp LICENSE "$hotfix_bundle/LICENSE"
python3 "$hotfix_dir/manifest.py" create "$hotfix_bundle" "$hotfix_arch" "$hotfix_version" "$PWD" "$hotfix_go"
python3 "$hotfix_dir/manifest.py" verify "$hotfix_bundle" "$hotfix_arch" "$hotfix_version"
# Publish the exact patched source and repository build inputs alongside the
# application packages. Go modules remain pinned by go.mod/go.sum.
hotfix_source_bundle="$hotfix_work/source-bundle"
cp -R "$PWD" "$hotfix_source_bundle"
mkdir -p "$hotfix_source_bundle/open-box-patch"
cp "$hotfix_dir"/*.sh "$hotfix_dir"/*.py "$hotfix_dir"/*.go "$hotfix_dir"/*.patch "$hotfix_dir/README.md" "$hotfix_source_bundle/open-box-patch/"
# 依赖库那份补丁改的是 go.mod 之外的东西,把打完补丁的那个文件也一并发出去,方便复现
mkdir -p "$hotfix_source_bundle/open-box-patch/sing-patched/common/bufio"
cp "$hotfix_sing_dir/common/bufio/cache.go" "$hotfix_source_bundle/open-box-patch/sing-patched/common/bufio/cache.go"
cp "$hotfix_dir/../dt-needed.py" "$hotfix_source_bundle/open-box-patch/"
COPYFILE_DISABLE=1 tar -czf "$hotfix_output/sing-box-$hotfix_version-source.tar.gz" -C "$hotfix_work" source-bundle
rm -rf "$hotfix_work"
printf 'Static binary: %s\n' "$hotfix_binary"
printf 'Tags: %s. No deployment or release was performed.\n' "$hotfix_tags"
