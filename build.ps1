# 构建 TaskbarFix：可选重建图标资源 → 编译到 dist → 复制托盘图标
#
#   .\build.ps1          日常编译（沿用已提交的 rsrc.syso）
#   .\build.ps1 -Icon    图标有变更时先重跑 rsrc 生成 rsrc.syso
param(
    [switch]$Icon
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Push-Location $root
try {
    New-Item -ItemType Directory -Force -Path dist | Out-Null

    if ($Icon) {
        if (-not (Get-Command rsrc -ErrorAction SilentlyContinue)) {
            throw "未找到 rsrc.exe，请先执行: go install github.com/akavel/rsrc@latest"
        }
        rsrc -ico assets\taskbarfix.ico -o cmd\taskbarfix\rsrc.syso -arch amd64
    }

    # -H=windowsgui：GUI 子系统，运行时不弹控制台窗口
    go build -trimpath -ldflags "-s -w -H=windowsgui" -o dist\taskbarfix.exe .\cmd\taskbarfix
    if ($LASTEXITCODE -ne 0) {
        throw "go build 失败（退出码 $LASTEXITCODE）"
    }

    # 托盘图标从 exe 同目录读取，必须与产物放在一起
    Copy-Item assets\taskbarfix.ico dist\taskbarfix.ico -Force

    Write-Host "构建完成: $root\dist\taskbarfix.exe"
}
finally {
    Pop-Location
}
