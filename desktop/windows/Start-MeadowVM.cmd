@echo off
setlocal DisableDelayedExpansion
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoLogo -NoProfile -File "%~dp0Start-MeadowVM.ps1"
if errorlevel 1 (
    echo.
    echo Setup did not finish. See README-Windows.md for requirements and troubleshooting.
    echo If Windows policy blocks PowerShell scripts, ask your administrator for an approved install.
    pause
    exit /b 1
)
exit /b 0
