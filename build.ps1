$ErrorActionPreference = "Stop"

$projectTmp = Join-Path $PSScriptRoot ".tmp"
New-Item -ItemType Directory -Force $projectTmp | Out-Null
$env:TMP = $projectTmp
$env:TEMP = $projectTmp

function Get-GitValue([string]$gitArgs, [string]$fallback) {
    try {
        $v = & git @($gitArgs.Split(" ")) 2>$null
        if ($LASTEXITCODE -eq 0 -and $v) { return ($v | Select-Object -First 1).Trim() }
    } catch { }
    return $fallback
}

if (-not $env:VERSION) {
    $env:VERSION = Get-GitValue "describe --tags --always --dirty" "dev"
}
if (-not $env:COMMIT) {
    $env:COMMIT = Get-GitValue "rev-parse --short HEAD" "none"
}
if (-not $env:BUILD_TIME) {
    $env:BUILD_TIME = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
}

$ldflags = "-s -w -X main.version=$env:VERSION -X main.commit=$env:COMMIT -X main.buildTime=$env:BUILD_TIME"

switch ($args[0]) {
    "build" {
        go build -trimpath -ldflags $ldflags -o bin/ftpup.exe ./cmd/ftpup
    }
    "test" { go test ./... }
    "vet"  { go vet ./... }
    "clean" {
        if (Test-Path bin) { Remove-Item -Recurse -Force bin }
        if (Test-Path dist) { Remove-Item -Recurse -Force dist }
    }
    "dist" {
        if (Test-Path bin) { Remove-Item -Recurse -Force bin }
        if (Test-Path dist) { Remove-Item -Recurse -Force dist }
        New-Item -ItemType Directory -Path dist | Out-Null
        $env:CGO_ENABLED = "0"
        $env:GOOS = "windows"; $env:GOARCH = "amd64"
        go build -trimpath -ldflags $ldflags -o "dist/ftpup_$($env:VERSION)_windows_amd64.exe" ./cmd/ftpup
        $env:GOOS = "linux"
        go build -trimpath -ldflags $ldflags -o "dist/ftpup_$($env:VERSION)_linux_amd64" ./cmd/ftpup
        $env:GOARCH = "arm64"
        go build -trimpath -ldflags $ldflags -o "dist/ftpup_$($env:VERSION)_linux_arm64" ./cmd/ftpup
        Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue
    }
    default {
        Write-Host "usage: .\build.ps1 {build|test|vet|clean|dist}"
        exit 1
    }
}
