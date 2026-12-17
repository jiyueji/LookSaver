@echo off
setlocal
cd /d "%~dp0"

rem PickSaver / LookSaver - one-click launcher for Windows.
rem Keep this window open while using the app; closing it stops the server.

if not exist "looksaver.exe" (
  echo [ERROR] looksaver.exe not found in this folder.
  echo Please extract the whole zip file first, then run this script again.
  pause
  exit /b 1
)

echo Starting LookSaver...
echo The browser will open at http://127.0.0.1:8080 in a few seconds.
echo Keep this window open. Press Ctrl+C or close it to stop.
echo.

start "" /b powershell -NoProfile -WindowStyle Hidden -Command "Start-Sleep -Seconds 2; Start-Process 'http://127.0.0.1:8080'"

looksaver.exe serve

echo.
echo LookSaver has stopped.
pause
