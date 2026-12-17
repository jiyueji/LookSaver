# 本地一键启动（Windows）。用法：
#   .\scripts\run-local.ps1                  # 用已有的 bin\looksaver.exe 启动
#   .\scripts\run-local.ps1 -Build           # 先编前端 + 后端，再启动（改了代码用这个）
#   .\scripts\run-local.ps1 -Mock            # 不连真夸克，写 data/mockdrive
#   .\scripts\run-local.ps1 -Port 8080       # 换端口
#   .\scripts\stop-local.ps1                 # 停止
#
# 做四件事：探测本机代理（抓 t.me 用）、固定 SECRET、后台起服务、等健康检查通过再打印地址。

param(
    [int]$Port = 18232,
    [string]$DB = './data/big.db',
    [string]$Proxy = '',
    [string]$AdminPassword = 'admin12345',
    [switch]$Mock,
    [switch]$Build
)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
Set-Location $root
$base = "http://127.0.0.1:$Port"

function Test-Up {
    try {
        return (Invoke-RestMethod -Uri "$base/healthz" -TimeoutSec 2).status -eq 'ok'
    } catch {
        return $false
    }
}

if (Test-Up) {
    Write-Host "已经在跑： $base"
    Write-Host '要重启用： .\scripts\stop-local.ps1  然后 .\scripts\run-local.ps1'
    return
}

if ($Build) {
    Write-Host '编译前端…'
    Push-Location (Join-Path $root 'web')
    & npm.cmd run build
    Pop-Location

    Write-Host '编译后端…'
    $go = $null
    $cmd = Get-Command go -ErrorAction SilentlyContinue
    if ($cmd) { $go = $cmd.Source }
    if (-not $go -and (Test-Path 'D:\tools\go\bin\go.exe')) { $go = 'D:\tools\go\bin\go.exe' }
    if (-not $go) { throw '找不到 go，先装 Go 或改脚本里的路径' }
    & $go build -ldflags '-s -w -X main.version=0.1.0' -o (Join-Path $root 'bin\looksaver.exe') ./cmd/looksaver
    if ($LASTEXITCODE -ne 0) { throw '后端编译失败，看上面的报错' }
}

$exe = Join-Path $root 'bin\looksaver.exe'
if (-not (Test-Path $exe)) { throw "没有 $exe ，第一次先跑： .\scripts\run-local.ps1 -Build" }

# SECRET 落盘固定，重启后已登录的会话不会全部失效
$secretFile = Join-Path $root 'data\.secret'
if (-not (Test-Path $secretFile)) {
    $dir = Split-Path $secretFile -Parent
    if (-not (Test-Path $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
    $bytes = New-Object byte[] 32
    $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
    $rng.GetBytes($bytes)
    $secret = ($bytes | ForEach-Object { $_.ToString('x2') }) -join ''
    Set-Content -LiteralPath $secretFile -Value $secret -NoNewline
}
$secret = (Get-Content -LiteralPath $secretFile -Raw).Trim()

# 代理：抓 Telegram 用。本机常见 7890/7897，探测到哪个用哪个
if (-not $Proxy) {
    foreach ($p in 7897, 7890, 10809, 1080) {
        $ok = Test-NetConnection -ComputerName 127.0.0.1 -Port $p -InformationLevel Quiet -WarningAction SilentlyContinue
        if ($ok) { $Proxy = "http://127.0.0.1:$p"; break }
    }
}

$env:LOOKSAVER_ADDR = ":$Port"
$env:LOOKSAVER_DB = $DB
if ($Mock) {
    $env:LOOKSAVER_DRIVE_MOCK = '1'
} else {
    $env:LOOKSAVER_DRIVE_MOCK = '0'
}
$env:LOOKSAVER_SECRET = $secret
$env:LOOKSAVER_ADMIN_PASSWORD = $AdminPassword
$env:LOOKSAVER_TG_BASE = 'https://t.me'
$env:LOOKSAVER_TG_PROXY = $Proxy
$env:LOOKSAVER_LOG_LEVEL = 'info'

# 用 cmd 的 start /b 起后台进程：这样脚本自己能立刻退出，
# 直接 Start-Process + 重定向的话，子进程会继承 stdout 句柄，把调用方卡在等 EOF。
$logOut = Join-Path $root 'data\srv.out.log'
$logErr = Join-Path $root 'data\srv.err.log'
$cmdLine = "/c start `"`" /b `"$exe`" serve >> `"$logOut`" 2>&1"
Start-Process -FilePath $env:ComSpec -ArgumentList $cmdLine -WorkingDirectory $root -WindowStyle Hidden

$ready = $false
for ($i = 0; $i -lt 20; $i++) {
    Start-Sleep -Milliseconds 500
    if (Test-Up) { $ready = $true; break }
}

$procId = ''
if ($ready) {
    $conn = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue
    if ($conn) { $procId = ($conn.OwningProcess | Select-Object -First 1) }
}
Set-Content -LiteralPath (Join-Path $root 'data\looksaver.pid') -Value $procId -NoNewline

if ($ready) {
    Write-Host "已启动： $base   (PID $procId)"
    Write-Host "数据库： $DB"
    if ($Mock) {
        Write-Host '夸克： 模拟盘（写 data\mockdrive，不碰真账号）'
    } else {
        Write-Host '夸克： 真实模式（要在 网盘 页绑定你自己的 Cookie）'
    }
    Write-Host "Telegram 代理： $(if ($Proxy) { $Proxy } else { '未探测到，抓频道会失败' })"
    Write-Host '日志： data\srv.out.log / data\srv.err.log      停止： .\scripts\stop-local.ps1'
} else {
    Write-Host '启动超时，下面是错误日志：'
    Get-Content (Join-Path $root 'data\srv.err.log') -Tail 20 -ErrorAction SilentlyContinue
    Get-Content (Join-Path $root 'data\srv.out.log') -Tail 10 -ErrorAction SilentlyContinue
}
