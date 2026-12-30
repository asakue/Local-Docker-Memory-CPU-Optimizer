@echo off
setlocal
cd /d "%~dp0"

if exist "dockertrim.exe" (
    set "BIN=dockertrim.exe"
) else if exist "dockertrim-windows-amd64.exe" (
    set "BIN=dockertrim-windows-amd64.exe"
) else if exist "dockertrim-windows-arm64.exe" (
    set "BIN=dockertrim-windows-arm64.exe"
) else (
    echo [ERROR] dockertrim executable not found in "%~dp0"
    pause
    exit /b 1
)

"%BIN%" %*
if errorlevel 1 pause
