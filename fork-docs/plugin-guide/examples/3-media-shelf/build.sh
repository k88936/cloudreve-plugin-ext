#!/bin/sh
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$DIR"

if [ ! -d frontend/node_modules ]; then
  npm --prefix frontend install --no-audit --no-fund
fi

rm -rf build
npm --prefix frontend run build
mkdir -p build/bin
(
  cd backend
  CGO_ENABLED=0 go build -trimpath -o ../build/bin/plugin .
)
tar -czf build/media_shelf.tar.gz manifest.json -C build bin ui
