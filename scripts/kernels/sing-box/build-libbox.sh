#!/bin/sh
# Client kernel library: the same patched source as the router kernel (prepare-source.sh), bound with gomobile.
# Same tags, linker flags and Go as build.sh; only the entry (experimental/libbox instead of cmd/sing-box) and the
# target differ. Our own Go package (clients/core/obclient, no sing-box imports) is bound into the same library.
# Does not deploy or publish. Spec: docs/superpowers/specs/2026-09-27-client-kernel-sync.md
#
# Usage: build-libbox.sh android|ios [output-dir]
# Needs: OPENBOX_GO_BINARY (or go in PATH);
#   android: an Android SDK with an NDK (ANDROID_HOME, default ~/Library/Android/sdk; ANDROID_NDK_HOME, default the
#            newest NDK there), a JDK 17+ (JAVA_HOME);
#   ios:     Xcode (iPhoneOS SDK). Output is Libbox.xcframework (physical arm64 device), iOS 17+.
# iOS adds with_low_memory and its optional content filter (Network Extension limit ~50 MB).
# Other kernel targets do not link QuickJS; manifest.py records the iOS inputs and extra tags.
set -eu

hotfix_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$hotfix_dir/versions.sh"
export SINGBOX_SOURCE_SHA256 SINGBOX_BUILD_TAGS
hotfix_target=${1:-android}
case "$hotfix_target" in android|ios) ;; *) echo 'Expected android or ios (macOS comes with the macOS client)' >&2; exit 2 ;; esac
hotfix_output=${2:-"$hotfix_dir/../../.build-cache/libbox"}
mkdir -p "$hotfix_output"
hotfix_output=$(CDPATH= cd -- "$hotfix_output" && pwd)
hotfix_go=${OPENBOX_GO_BINARY:-go}
hotfix_go=$(command -v "$hotfix_go")
hotfix_version=$SINGBOX_VERSION
hotfix_client_dir=$(CDPATH= cd -- "$hotfix_dir/../../clients/core/obclient" 2>/dev/null && pwd || true)

. "$hotfix_dir/prepare-source.sh"

hotfix_run_patch_tests
# GOOS=android 也算 linux:common/openbox 的 nftables / 连接跟踪那半会编进来(没有 OPENBOX_DIRECT_ANSWER_FLAG
# 环境变量就不启用),按目标平台 vet 一遍。iOS 编进的是空实现,同样按目标平台 vet
hotfix_tags=$SINGBOX_BUILD_TAGS
if [ "$hotfix_target" = ios ]; then
  hotfix_tags="$SINGBOX_BUILD_TAGS,with_low_memory,with_content_filter"
  # ios/arm64 只能外部(cgo)链接,go 命令连 vet 都要求开 cgo:用 Xcode 的 clang 和 iPhoneOS SDK
  hotfix_ios_cc="$(xcrun --sdk iphoneos -f clang) -isysroot $(xcrun --sdk iphoneos --show-sdk-path) -arch arm64 -miphoneos-version-min=17.0"
  CGO_ENABLED=1 GOOS=ios GOARCH=arm64 CC="$hotfix_ios_cc" "$hotfix_go" vet -tags "$hotfix_tags" ./common/openbox ./dns ./experimental/clashapi ./protocol/tun
else
  CGO_ENABLED=0 GOOS=android GOARCH=arm64 "$hotfix_go" vet -tags "$SINGBOX_BUILD_TAGS" ./common/openbox ./dns ./experimental/clashapi ./protocol/tun
fi

# obclient 和共用 Go 配置引擎与 libbox 一次绑定,复用隧道进程已有的 Go 运行时。
hotfix_packages=./experimental/libbox
if [ -n "$hotfix_client_dir" ] && ls "$hotfix_client_dir"/*.go >/dev/null 2>&1; then
  python3 "$hotfix_dir/integrate-client-engine.py" "$hotfix_go"
  mkdir -p experimental/obclient
  for f in "$hotfix_client_dir"/*.go; do
    case "$f" in *_test.go) ;; *) cp "$f" experimental/obclient/ ;; esac
  done
  hotfix_packages="$hotfix_packages ./experimental/obclient"
else
  hotfix_client_dir=''
fi

if [ "$hotfix_target" = ios ]; then
  python3 "$hotfix_dir/integrate-content-filter.py" "$hotfix_src"
  cp "$hotfix_dir/content_filter_route_test.go" route/openbox_content_filter_test.go
  "$hotfix_go" mod edit -require=github.com/buke/quickjs-go@v0.7.7 -require=github.com/dlclark/regexp2@v1.12.0 -require=github.com/andybalholm/brotli@v1.0.6
  python3 "$hotfix_dir/../../clients/filter/quickjs/prepare-quickjs.py" "$hotfix_go" "$hotfix_src/third_party/quickjs-patched"
  "$hotfix_go" mod edit -replace=github.com/buke/quickjs-go=./third_party/quickjs-patched
  "$hotfix_go" mod tidy
  hotfix_quickjs_resolved=$("$hotfix_go" list -m -f '{{.Replace.Dir}}' github.com/buke/quickjs-go)
  [ "$(CDPATH= cd -- "$hotfix_quickjs_resolved" && pwd -P)" = "$(CDPATH= cd -- "$hotfix_src/third_party/quickjs-patched" && pwd -P)" ] || {
    echo 'iOS requires the prepared read-only QuickJS dependency' >&2; exit 1;
  }
  # Production iOS must fail at compile time if gomobile resolves QuickJS without NewReadOnlyUint8Array.
  cat > common/openboxfilter/openbox_readonly_binding.go <<'EOF'
package obfilter
import "github.com/buke/quickjs-go"
var _ interface { NewReadOnlyUint8Array([]byte) *quickjs.Value } = (*quickjs.Context)(nil)
EOF
  OPENBOX_GO_BINARY="$hotfix_go" OPENBOX_QUICKJS_PREPARED="$hotfix_src/third_party/quickjs-patched" \
    sh "$hotfix_dir/../../clients/filter/quickjs/test-quickjs-readonly.sh" -count=1 -timeout=90s \
      -run '^(TestVerifiedReadOnlyBody|TestUnverifiedScriptRetainsWritableIndependentBody|TestBundledYouTubeThreeMiBWatchWithinBorrowedLedger|TestBundledYouTubeReadOnlyInputThroughFourMiB|TestSlowDownstreamReaderDoesNotBlockSubsequentBodyLease)'
  CGO_ENABLED=1 "$hotfix_go" test -ldflags='-checklinkname=0' -tags "$hotfix_tags" ./route -run '^TestOpenBox(ScriptDial|FilterDial)' -count=1
  hotfix_packages="$hotfix_packages ./experimental/obfilter"
fi

# gomobile 用上游 go.mod 锁定的 SagerNet 版本(官方 sing-box 客户端用的同一个),装进单独目录,
# 不碰 ~/go/bin 里别的项目在用的官方 gomobile
hotfix_gomobile_version=$("$hotfix_go" list -m -f '{{.Version}}' github.com/sagernet/gomobile)
hotfix_gobin="$hotfix_output/.gomobile-$hotfix_gomobile_version"
GOBIN="$hotfix_gobin" "$hotfix_go" install github.com/sagernet/gomobile/cmd/gomobile github.com/sagernet/gomobile/cmd/gobind
PATH="$hotfix_gobin:$(dirname "$hotfix_go"):$PATH"
export PATH
# gomobile 临时替换 GOPATH；依赖查询仍复用已验证的模块缓存。
GOMODCACHE=$("$hotfix_go" env GOMODCACHE)
export GOMODCACHE

if [ "$hotfix_target" = ios ]; then
  xcrun --sdk iphoneos --show-sdk-path >/dev/null 2>&1 || { echo 'No iPhoneOS SDK: install Xcode' >&2; exit 1; }
  # gomobile replaces GOFLAGS for each Apple target. A build-local go shim
  # supplies -toolexec explicitly; neither the installed Go nor module cache
  # is modified. The cgo tool ID includes the alignment script's hash.
  hotfix_go_shim="$hotfix_work/go-aligned"
  mkdir -p "$hotfix_go_shim"
  cat > "$hotfix_go_shim/go" <<EOF
#!/bin/sh
if [ "\$1" = build ]; then
  shift
  exec "$hotfix_go" build -toolexec "$hotfix_dir/cgo-align.py" "\$@"
fi
exec "$hotfix_go" "\$@"
EOF
  chmod +x "$hotfix_go_shim/go"
  PATH="$hotfix_go_shim:$PATH"
  export PATH
  hotfix_bundle="$hotfix_output/libbox-$hotfix_version-ios"
  rm -rf "$hotfix_bundle"
  mkdir -p "$hotfix_bundle"
  # 必须显式指定架构。SagerNet gomobile 对裸 -target ios 会自动追加模拟器。
  gomobile bind -v -o "$hotfix_bundle/Libbox.xcframework" -target ios/arm64 -iosversion 17.0 \
    -trimpath -buildvcs=false -ldflags "$hotfix_ldflags" -tags "$hotfix_tags" $hotfix_packages
  cp LICENSE "$hotfix_bundle/LICENSE"
  OPENBOX_LIBBOX_EXTRA_TAGS=with_low_memory,with_content_filter python3 "$hotfix_dir/manifest.py" create-libbox "$hotfix_bundle" ios-arm64 "$hotfix_version" "$hotfix_go" "$hotfix_client_dir"
  python3 "$hotfix_dir/manifest.py" verify-libbox "$hotfix_bundle" ios-arm64 "$hotfix_version"
  cd /
  rm -rf "$hotfix_work"
  printf 'Library: %s\n' "$hotfix_bundle/Libbox.xcframework"
  printf 'Tags: %s. No deployment or release was performed.\n' "$hotfix_tags"
  exit 0
fi

[ -n "${JAVA_HOME:-}" ] && PATH="$JAVA_HOME/bin:$PATH"
javac -version >/dev/null 2>&1 || { echo 'No working javac: set JAVA_HOME to a JDK 17+' >&2; exit 1; }
ANDROID_HOME=${ANDROID_HOME:-$HOME/Library/Android/sdk}
if [ -z "${ANDROID_NDK_HOME:-}" ]; then
  ANDROID_NDK_HOME=$(ls -d "$ANDROID_HOME"/ndk/* 2>/dev/null | sort -V | tail -1)
fi
[ -d "$ANDROID_NDK_HOME" ] || { echo "No Android NDK found (ANDROID_NDK_HOME / $ANDROID_HOME/ndk)" >&2; exit 1; }
export ANDROID_HOME ANDROID_NDK_HOME

hotfix_bundle="$hotfix_output/libbox-$hotfix_version-android-arm64"
rm -rf "$hotfix_bundle"
mkdir -p "$hotfix_bundle"
# 包名和 App 的包名同一个命名空间(类是 com.openbox.app.kernel.libbox.* / .obclient.*;正式版 App 里不带任何个人 / 组织标识,
# 用户 2026-10-04),so 叫 libbox.so;
# -androidapi 和 App 的 minSdk 一致;不限 GOMAXPROCS(用满所有核,同 iOS 段)
gomobile bind -v -o "$hotfix_bundle/libbox.aar" -target android/arm64 -androidapi 31 \
  -javapkg=com.openbox.app.kernel -libname=box -trimpath -buildvcs=false \
  -ldflags "$hotfix_ldflags" -tags "$SINGBOX_BUILD_TAGS" $hotfix_packages
cp LICENSE "$hotfix_bundle/LICENSE"
python3 "$hotfix_dir/manifest.py" create-libbox "$hotfix_bundle" android-arm64 "$hotfix_version" "$hotfix_go" "$hotfix_client_dir"
python3 "$hotfix_dir/manifest.py" verify-libbox "$hotfix_bundle" android-arm64 "$hotfix_version"
cd /
rm -rf "$hotfix_work"
printf 'Library: %s\n' "$hotfix_bundle/libbox.aar"
printf 'Tags: %s. No deployment or release was performed.\n' "$SINGBOX_BUILD_TAGS"
