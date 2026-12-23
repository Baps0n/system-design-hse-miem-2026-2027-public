#!/usr/bin/env bash
# Из soldout. Все версии компилируем одним локальным Go для платформы стенда.
set -euo pipefail
version=${1:?baseline, opt1 или opt2}
case $version in baseline|opt1|opt2) ;; *) exit 2;; esac
export BUILDX_GIT_INFO=false GOFLAGS=-buildvcs=false GOVCS='*:off'
image="soldout:hw1-v2-local-$version"
tmp=$(mktemp -d /tmp/v2-app-XXXXXXXX)
arch=$(docker image inspect soldout:hw1-v2-stage2 --format '{{.Architecture}}')
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.version=hw1" -o "$tmp/soldout" ./cmd/soldout
go version
go tool buildid "$tmp/soldout"
printf 'FROM soldout:hw1-v2-stage2\nCOPY soldout /soldout\n' > "$tmp/Dockerfile"
docker build -t "$image" "$tmp"
docker image inspect "$image" --format '{{.Id}}'
rm -f "$tmp/soldout" "$tmp/Dockerfile"
rmdir "$tmp"
