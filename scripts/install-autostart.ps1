# 让 LookSaver 开机（登录）自动跑，并且挂了 5 分钟内自动拉起。用法：
#   .\scripts\install-autostart.ps1          # 注册计划任务（当前用户登录后生效）
#   .\scripts\install-autostart.ps1 -Remove  # 取消自启
#
# 原理：计划任务调用 run-local.ps1；那个脚本发现服务已经在跑就直接返回，所以定时重复调用是幂等的。
# 需要管理员权限的地方主要是 -Remove；注册当前用户的登录任务通常不需要提权。

param(
    [switch]$Remove,
    [int]$Port = 18232
)

$ErrorActionPreference = 'Stop'
$taskName = 'LookSaver-Local'
$root = Split-Path $PSScriptRoot -Parent

if ($Remove) {
    $t = Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
    if ($t) {
        Unregister-ScheduledTask -TaskName $taskName -Confirm:$false
        Write-Host "已取消自启： $taskName"
    } else {
        Write-Host "没有这个任务： $taskName"
    }
    return
}

$shell = (Get-Command pwsh -ErrorAction SilentlyContinue).Source
if (-not $shell) { $shell = "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" }
$script = Join-Path $PSScriptRoot 'run-local.ps1'

$action = New-ScheduledTaskAction -Execute $shell `
    -Argument "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$script`" -Port $Port" `
    -WorkingDirectory $root

$triggerLogon = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME

$triggerRepeat = $null
try {
    $triggerRepeat = New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(1) `
        -RepetitionInterval (New-TimeSpan -Minutes 5) `
        -RepetitionDuration (New-TimeSpan -Days 9999)
} catch {
    Write-Host '（本机不支持带重复周期的触发器，退化为只做登录自启）'
}

$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -StartWhenAvailable -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Minutes 10)

$triggers = @($triggerLogon)
if ($triggerRepeat) { $triggers += $triggerRepeat }

Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $triggers -Settings $settings `
    -Description 'LookSaver 本地服务：登录自启，挂了自动拉起' -Force | Out-Null

Write-Host "已注册： $taskName"
Write-Host "  登录时自动启动；每 5 分钟检查一次，没跑就拉起（服务已在跑时脚本直接返回，不会重复起）"
Write-Host '  立即跑一次： Start-ScheduledTask -TaskName LookSaver-Local'
Write-Host '  取消自启：   .\scripts\install-autostart.ps1 -Remove'
