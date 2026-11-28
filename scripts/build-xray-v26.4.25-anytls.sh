#!/bin/sh
set -eu

if [ "$#" -lt 2 ]; then
  echo "Usage: $0 <arch> <output-binary>" >&2
  exit 1
fi

ARCH="$1"
OUTPUT_BIN="$2"
XRAY_TAG="${XRAY_TAG:-v26.4.25}"
ANYTLS_REPO="${ANYTLS_REPO:-https://github.com/PhoenixNil/Xray-core.git}"
ANYTLS_COMMIT="${ANYTLS_COMMIT:-6a4f4b73566c100da86049dff9bce9fc17840c97}"

TMP_DIR=$(mktemp -d)
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT INT TERM

git clone --depth=1 --branch "$XRAY_TAG" https://github.com/XTLS/Xray-core.git "$TMP_DIR/xray-core"
git clone --depth=1 "$ANYTLS_REPO" "$TMP_DIR/xray-anytls"
git -C "$TMP_DIR/xray-anytls" fetch --depth=1 origin "$ANYTLS_COMMIT"
git -C "$TMP_DIR/xray-anytls" checkout "$ANYTLS_COMMIT"

cp -R "$TMP_DIR/xray-anytls/proxy/anytls" "$TMP_DIR/xray-core/proxy/anytls"
cp "$TMP_DIR/xray-anytls/infra/conf/anytls.go" "$TMP_DIR/xray-core/infra/conf/anytls.go"
cp "$TMP_DIR/xray-anytls/infra/conf/anytls_test.go" "$TMP_DIR/xray-core/infra/conf/anytls_test.go"

awk '
  /"hysteria":[[:space:]]*func\(\)[[:space:]]*interface\{\}[[:space:]]*\{[[:space:]]*return[[:space:]]+new\(HysteriaServerConfig\)[[:space:]]*\},/ {
    print
    print "\t\t\"anytls\":        func() interface{} { return new(AnyTLSServerConfig) },"
    next
  }
  /"hysteria":[[:space:]]*func\(\)[[:space:]]*interface\{\}[[:space:]]*\{[[:space:]]*return[[:space:]]+new\(HysteriaClientConfig\)[[:space:]]*\},/ {
    print
    print "\t\t\"anytls\":      func() interface{} { return new(AnyTLSClientConfig) },"
    next
  }
  { print }
' "$TMP_DIR/xray-core/infra/conf/xray.go" > "$TMP_DIR/xray-core/infra/conf/xray.go.tmp"
mv "$TMP_DIR/xray-core/infra/conf/xray.go.tmp" "$TMP_DIR/xray-core/infra/conf/xray.go"

awk '
  /_ "github\.com\/xtls\/xray-core\/proxy\/blackhole"/ {
    print "\t_ \"github.com/xtls/xray-core/proxy/anytls\""
  }
  { print }
' "$TMP_DIR/xray-core/main/distro/all/all.go" > "$TMP_DIR/xray-core/main/distro/all/all.go.tmp"
mv "$TMP_DIR/xray-core/main/distro/all/all.go.tmp" "$TMP_DIR/xray-core/main/distro/all/all.go"

grep -q 'AnyTLSServerConfig' "$TMP_DIR/xray-core/infra/conf/xray.go"
grep -q 'AnyTLSClientConfig' "$TMP_DIR/xray-core/infra/conf/xray.go"
grep -q 'proxy/anytls' "$TMP_DIR/xray-core/main/distro/all/all.go"

mkdir -p "$(dirname "$OUTPUT_BIN")"
ABS_OUT="$(cd "$(dirname "$OUTPUT_BIN")" && pwd)/$(basename "$OUTPUT_BIN")"

cd "$TMP_DIR/xray-core"
CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build \
  -o "$ABS_OUT" \
  -trimpath -buildvcs=false \
  -ldflags="-X github.com/xtls/xray-core/core.build=3x-ui-anytls -s -w -buildid=" \
  ./main
