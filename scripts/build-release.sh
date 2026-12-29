#!/usr/bin/env bash
# Builds every release archive into dist/. Usage: scripts/build-release.sh v0.1.0
set -euo pipefail
version=${1:?version}
rm -rf dist
mkdir -p dist
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  os=${target%/*} arch=${target#*/}
  work=$(mktemp -d)
  name=pagequake
  [ "$os" = windows ] && name=pagequake.exe
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$work/$name" .
  cp LICENSE README.md "$work"
  tar -czf "dist/pagequake-$os-$arch.tar.gz" -C "$work" "$name" LICENSE README.md
  rm -rf "$work"
done
cd dist
sha256sum -- *.tar.gz > SHA256SUMS.txt
