#!/bin/sh
# Builds one file, "PCWatch Desktop.exe", with the service inside it.
set -e
cd "$(dirname "$0")"
out=${1:-.}
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
go build -trimpath -ldflags="-s -w $LDFLAGS" -o desktop/pcwatch.bin .
go build -trimpath -tags "release $TAGS" -ldflags="-s -w -H windowsgui $LDFLAGS" -o "$out/PCWatch Desktop.exe" ./desktop
rm desktop/pcwatch.bin
