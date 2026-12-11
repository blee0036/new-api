#!/bin/sh
# Builds static Linux binaries for amd64 and arm64 into dist/.
set -eu
cd "$(dirname "$0")"
for arch in amd64 arm64; do
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "-s -w" -o "dist/log-backup-linux-$arch" .
	echo "dist/log-backup-linux-$arch"
done
