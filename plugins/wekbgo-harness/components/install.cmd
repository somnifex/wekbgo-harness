@echo off
setlocal
"%LOCALAPPDATA%\Programs\DeepSeek Harness\resources\runtime\primary-runtime\dependencies\python\python.exe" -I -B "%~dp0install.py" %*
if errorlevel 1 pause
