# 一键启动开发服务：准备 bin\.env → 按需编译 → 运行。
#
# 用法：
#   .\scripts\dev.ps1           bin\server.exe 不存在时自动编译
#   .\scripts\dev.ps1 -Build    强制重新编译
#
# 程序只读取「可执行文件所在目录」的 .env，所以这里准备的是 bin\.env；
# 进程环境变量优先于该文件，需要临时改参数时直接设置环境变量即可。
param([switch]$Build)

$ErrorActionPreference = "Stop"
Set-Location (Split-Path $PSScriptRoot -Parent)

if (-not (Test-Path .\bin\.env) -and (Test-Path .\.env.example)) {
    Copy-Item .\.env.example .\bin\.env
    Write-Host "已从 .env.example 生成 bin\.env，按需修改后重新运行。" -ForegroundColor Yellow
}

$env:CGO_ENABLED = "0"
if ($Build -or -not (Test-Path .\bin\server.exe)) {
    go build -o .\bin\server.exe .\cmd\server
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

& .\bin\server.exe
