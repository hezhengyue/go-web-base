# Build production release packages. Each archive contains only the single
# binary, .env.example and documentation; .env, data/ and certificates are
# never packaged.
#
# Usage:
#   .\package.ps1
#   .\package.ps1 -OutDir D:\tmp\goweb-release
param(
    [string]$OutDir = ""
)

$ErrorActionPreference = "Stop"
$root = $PSScriptRoot
$stageRoot = $null
Push-Location $root
try {
    $stamp = Get-Date -Format "yyyyMMdd-HHmm"
    if (-not $OutDir) {
        $OutDir = Join-Path $root "dist\go-web-base-$stamp"
    }
    New-Item -ItemType Directory -Path $OutDir -Force | Out-Null
    $stageRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("goweb-release-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Path $stageRoot -Force | Out-Null

    $docs = @("README.md", "CONFIG.md", "TLS.md", "SERVICE.md", ".env.example",
        "docs/import-export.md", "docs/csv-schema.md", "docs/development.md",
        "docs/backup-restore.md")

    function Build-Binary([string]$goos, [string]$goarch, [string]$output) {
        $env:CGO_ENABLED = "0"
        $env:GOOS = $goos
        $env:GOARCH = $goarch
        & go build -trimpath -ldflags "-s -w" -o $output ./cmd/server
        if ($LASTEXITCODE -ne 0) { throw "go build failed for $goos/$goarch" }
    }

    function Stage([string]$name, [string]$binary, [string]$targetName) {
        $dir = Join-Path $stageRoot $name
        New-Item -ItemType Directory -Path $dir -Force | Out-Null
        Copy-Item -LiteralPath $binary -Destination (Join-Path $dir $targetName) -Force
        foreach ($doc in $docs) {
            $dest = Join-Path $dir $doc
            New-Item -ItemType Directory -Path (Split-Path -Parent $dest) -Force | Out-Null
            Copy-Item -LiteralPath (Join-Path $root $doc) -Destination $dest -Force
        }
        # Never ship runtime state, especially the real .env. The template only
        # carries .env.example; config.Load creates .env on first run.
        foreach ($forbidden in @(".env", "data")) {
            if (Test-Path -LiteralPath (Join-Path $dir $forbidden)) {
                throw "release staging unexpectedly contains $forbidden"
            }
        }
        return $dir
    }

    $winExe = Join-Path $stageRoot "server.exe"
    Build-Binary "windows" "amd64" $winExe
    $winDir = Stage "windows-amd64" $winExe "server.exe"
    $winZip = Join-Path $OutDir "go-web-base-windows-amd64.zip"
    if (Test-Path -LiteralPath $winZip) { Remove-Item -LiteralPath $winZip -Force }
    Compress-Archive -Path (Join-Path $winDir "*") -DestinationPath $winZip -CompressionLevel Optimal

    $linuxAmd64 = Join-Path $stageRoot "goweb-linux-amd64"
    Build-Binary "linux" "amd64" $linuxAmd64
    $linuxAmd64Dir = Stage "linux-amd64" $linuxAmd64 "server"
    $linuxAmd64Zip = Join-Path $OutDir "go-web-base-linux-amd64.zip"
    if (Test-Path -LiteralPath $linuxAmd64Zip) { Remove-Item -LiteralPath $linuxAmd64Zip -Force }
    Compress-Archive -Path (Join-Path $linuxAmd64Dir "*") -DestinationPath $linuxAmd64Zip -CompressionLevel Optimal

    $linuxArm64 = Join-Path $stageRoot "goweb-linux-arm64"
    Build-Binary "linux" "arm64" $linuxArm64
    $linuxArm64Dir = Stage "linux-arm64" $linuxArm64 "server"
    $linuxArm64Zip = Join-Path $OutDir "go-web-base-linux-arm64.zip"
    if (Test-Path -LiteralPath $linuxArm64Zip) { Remove-Item -LiteralPath $linuxArm64Zip -Force }
    Compress-Archive -Path (Join-Path $linuxArm64Dir "*") -DestinationPath $linuxArm64Zip -CompressionLevel Optimal

    Get-ChildItem -LiteralPath $OutDir -Filter "*.zip" |
        Select-Object FullName, @{Name = "KB"; Expression = { [math]::Round($_.Length / 1KB, 1) } }
}
finally {
    if ($stageRoot -and (Test-Path -LiteralPath $stageRoot)) {
        Remove-Item -LiteralPath $stageRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
    Pop-Location
}
