# 停止本地 LookSaver。用法：
#   .\scripts\stop-local.ps1            # 停止 18232 上的实例
#   .\scripts\stop-local.ps1 -Port 8080
#
# 只停名为 looksaver 的进程，端口被别的程序占着时不乱杀。

param([int]$Port = 18232)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent

$conn = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue
if (-not $conn) {
    Write-Host "端口 $Port 上没有服务在跑"
    return
}

$stopped = @()
foreach ($p in ($conn.OwningProcess | Select-Object -Unique)) {
    $proc = Get-Process -Id $p -ErrorAction SilentlyContinue
    if (-not $proc) { continue }
    if ($proc.ProcessName -eq 'looksaver') {
        Stop-Process -Id $p -Force
        $stopped += $p
    } else {
        Write-Host "端口 $Port 被 $($proc.ProcessName) (PID $p) 占用，不是 looksaver，没有动它"
    }
}

if ($stopped.Count -gt 0) {
    $pidFile = Join-Path $root 'data\looksaver.pid'
    if (Test-Path $pidFile) { Remove-Item -LiteralPath $pidFile -Force -ErrorAction SilentlyContinue }
    Write-Host "已停止： PID $($stopped -join ', ')"
} else {
    Write-Host '没有找到 looksaver 进程'
}
