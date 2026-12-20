@echo off
setlocal
where py >nul 2>nul
if errorlevel 1 (
    echo Python Launcher nicht gefunden.
    echo Python 3.9 oder neuer von https://www.python.org/downloads/ installieren.
    pause
    exit /b 1
)
py -3 "%~dp0kontakt_sync.py" %*
set "STATUS=%ERRORLEVEL%"
if not "%STATUS%"=="0" echo.
if not "%STATUS%"=="0" echo Das Skript wurde mit einem Fehler beendet.
pause
exit /b %STATUS%
