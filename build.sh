#!/usr/bin/env bash
# build.sh - Linux 等价脚本，与 build.ps1 功能一致。
# 用法: ./build.sh {build|test|vet|clean|dist}
set -euo pipefail

projectTmp="$PWD/.tmp"
mkdir -p "$projectTmp"
export TMPDIR="$projectTmp"

# gitValue 运行 git 命令并返回首行输出（去除空白）；失败时返回非零。
gitValue() {
    local out
    out=$(git "$@" 2>/dev/null | head -n1) || return 1
    printf '%s' "${out//[[:space:]]/}"
}

if [[ -z "${VERSION:-}" ]]; then
    VERSION="$(gitValue describe --tags --always --dirty || echo dev)"
fi
if [[ -z "${COMMIT:-}" ]]; then
    COMMIT="$(gitValue rev-parse --short HEAD || echo none)"
fi
if [[ -z "${BUILD_TIME:-}" ]]; then
    BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
fi

ldflags="-s -w -X main.version=$VERSION -X main.commit=$COMMIT -X main.buildTime=$BUILD_TIME"

cmd="${1:-}"
case "$cmd" in
    build)
        go build -trimpath -ldflags "$ldflags" -o bin/ftpup ./cmd/ftpup
        ;;
    test)
        go test ./...
        ;;
    vet)
        go vet ./...
        ;;
    clean)
        rm -rf bin dist
        ;;
    dist)
        rm -rf bin dist
        mkdir -p dist
        CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$ldflags" -o "dist/ftpup_${VERSION}_windows_amd64.exe" ./cmd/ftpup
        CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "$ldflags" -o "dist/ftpup_${VERSION}_linux_amd64" ./cmd/ftpup
        CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "$ldflags" -o "dist/ftpup_${VERSION}_linux_arm64" ./cmd/ftpup
        ;;
    *)
        echo "usage: ./build.sh {build|test|vet|clean|dist}"
        exit 1
        ;;
esac
