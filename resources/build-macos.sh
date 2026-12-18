#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p dist
work=$(mktemp -d "$PWD/dist/build.XXXXXX")
trap 'rm -rf "$work"' EXIT
app="$work/AUDN Bugs Fixer.app"
contents="$app/Contents"
bin="$contents/MacOS/audn-bugs-fixer"
icons="$work/AppIcon.iconset"
mkdir -p "$contents/MacOS" "$contents/Resources" "$icons"
cp resources/Info.plist "$contents/Info.plist"
plutil -lint "$contents/Info.plist"
for size in 16 32 128 256 512; do
    rsvg-convert -w "$size" -h "$size" dashboard/icon.svg -o "$icons/icon_${size}x${size}.png"
    rsvg-convert -w "$((2*size))" -h "$((2*size))" dashboard/icon.svg -o "$icons/icon_${size}x${size}@2x.png"
done
iconutil -c icns "$icons" -o "$contents/Resources/AppIcon.icns"
export CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=13.0
for arch in arm64 amd64; do
    echo "Building macOS $arch"
    GOARCH=$arch go build -trimpath -buildvcs=false -ldflags="-s -w" -o "$work/$arch" .
done
lipo -create "$work/arm64" "$work/amd64" -output "$bin"
archs=$(lipo -archs "$bin")
echo "$archs"
[[ "$archs" == "x86_64 arm64" || "$archs" == "arm64 x86_64" ]]
codesign --force --sign - --timestamp=none "$app"
codesign --verify --strict --deep --verbose "$app"
ditto -c -k --norsrc --keepParent "$app" "$work/mac.zip"
mv "$work/mac.zip" dist/AUDN-Bugs-Fixer-macOS.zip
