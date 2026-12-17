#!/usr/bin/env sh
# LookSaver one-click launcher for Linux / macOS.
# Keep this terminal open while using the app; Ctrl+C stops the server.

cd "$(dirname "$0")" || exit 1

if [ ! -x "./looksaver" ]; then
  chmod +x ./looksaver 2>/dev/null || true
fi

if [ ! -x "./looksaver" ]; then
  echo "[ERROR] ./looksaver not found or not executable."
  echo "Extract the whole archive first, then run: chmod +x looksaver start.sh && ./start.sh"
  exit 1
fi

echo "Starting LookSaver at http://127.0.0.1:8080 ..."
(
  sleep 2
  if command -v xdg-open >/dev/null 2>&1; then
    xdg-open "http://127.0.0.1:8080" >/dev/null 2>&1 || true
  elif command -v open >/dev/null 2>&1; then
    open "http://127.0.0.1:8080" >/dev/null 2>&1 || true
  fi
) &

exec ./looksaver serve
