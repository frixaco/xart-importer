#!/bin/sh
# Builds the Photos helper (macOS) and the refs binaries in dist/.
set -eu
cd "$(dirname "$0")"
if [ "$(uname)" = Darwin ]; then
  for arch in arm64 x86_64; do
    swiftc -O -target "$arch-apple-macos13" photos/import.swift -o "photos/photos-import-$arch" \
      -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __info_plist -Xlinker photos/Info.plist
  done
  lipo -create photos/photos-import-arm64 photos/photos-import-x86_64 -output photos/photos-import
  rm photos/photos-import-arm64 photos/photos-import-x86_64
fi
mkdir -p dist
for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64; do
  os=${target%/*}; arch=${target#*/}
  ext=""; [ "$os" = windows ] && ext=.exe
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "dist/refs-$os-$arch$ext" .
done
ls -lh dist
