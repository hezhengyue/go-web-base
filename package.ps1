# 生成干净的发布包：只收 git 跟踪的文件，运行数据（.env / data / 日志 / bin）一律不进包。
# 用法：
#   .\package.ps1                 -> dist\go-web-base-<yyyyMMdd-HHmm>.zip
#   .\package.ps1 -Out D:\gw.zip
param(
    [string]$Out = ""
)

$ErrorActionPreference = "Stop"
$root = $PSScriptRoot
Push-Location $root
try {
    $isRepo = (Test-Path (Join-Path $root ".git"))
    if (-not $isRepo) {
        throw "不是在 git 仓库里运行：请联系作者，或手工按 README「发布打包」清单排除 .env / data / *.log 后再压缩。"
    }

    # 收录“已跟踪 + 未跟踪但未被忽略”的文件：新写的源码也能进包，而 .env / data / 日志
    # 仍被 .gitignore 挡在外面。
    $files = & git ls-files --cached --others --exclude-standard
    if ($LASTEXITCODE -ne 0 -or -not $files) {
        throw "git ls-files 没有返回文件，确认仓库状态。"
    }

    # 双保险：即使有人误把运行数据提交进库，也在打包阶段剔除。
    $blocked = @(
        '(^|/)\.env$',
        '(^|/)data/',
        '\.db$', '\.db-wal$', '\.db-shm$',
        '\.log$',
        '^bin/',
        '^dist/'
    )
    $keep = foreach ($f in $files) {
        $rel = $f -replace '\\', '/'
        $skip = $false
        foreach ($p in $blocked) {
            if ($rel -match $p) { $skip = $true; break }
        }
        if (-not $skip) { $f }
    }
    if (-not $keep) { throw "过滤后没有可打包文件。" }

    $stamp = Get-Date -Format "yyyyMMdd-HHmm"
    if (-not $Out) {
        $Out = Join-Path $root "dist\go-web-base-$stamp.zip"
    }
    $outDir = Split-Path -Parent $Out
    if ($outDir -and -not (Test-Path $outDir)) { New-Item -ItemType Directory -Path $outDir -Force | Out-Null }

    $stage = Join-Path ([System.IO.Path]::GetTempPath()) ("gwpack-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Path $stage -Force | Out-Null
    try {
        foreach ($f in $keep) {
            $src = Join-Path $root $f
            if (-not (Test-Path -LiteralPath $src)) { continue }
            $dst = Join-Path $stage $f
            $dstDir = Split-Path -Parent $dst
            if (-not (Test-Path -LiteralPath $dstDir)) { New-Item -ItemType Directory -Path $dstDir -Force | Out-Null }
            Copy-Item -LiteralPath $src -Destination $dst -Force
        }
        if (Test-Path -LiteralPath $Out) { Remove-Item -LiteralPath $Out -Force }
        Compress-Archive -Path (Join-Path $stage "*") -DestinationPath $Out -CompressionLevel Optimal
    }
    finally {
        Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue
    }

    $item = Get-Item -LiteralPath $Out
    "打包完成：$($item.FullName)（$([math]::Round($item.Length / 1KB, 1)) KB，$($keep.Count) 个文件）"
}
finally {
    Pop-Location
}
