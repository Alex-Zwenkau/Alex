@echo off
setlocal
set "SYNC_EXE=%~dp0KontaktSync.exe"
if /i "%PROCESSOR_ARCHITECTURE%"=="x86" set "SYNC_EXE=%~dp0KontaktSync-x86.exe"
if not exist "%SYNC_EXE%" (
    echo Die Kontakt-Sync-Exe wurde nicht gefunden.
    echo Bitte KontaktSync.exe und KontaktSync-x86.exe im selben Ordner belassen.
    pause
    exit /b 1
)
"%SYNC_EXE%" %*
set "STATUS=%ERRORLEVEL%"
if not "%STATUS%"=="0" echo.
if not "%STATUS%"=="0" echo Das Programm wurde mit einem Fehler beendet.
pause
exit /b %STATUS%
