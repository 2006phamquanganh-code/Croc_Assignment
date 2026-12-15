@echo off
setlocal
cd /d "%~dp0"
if not exist "%~dp0croc-demo.exe" (
  echo Chua tim thay croc-demo.exe. Can ban build co tinh nang call.
  pause
  exit /b 1
)
echo.
echo Croc Call - Goi video va chat bao mat
echo.
echo [1] Tao cuoc goi moi - gui ma cho nguoi kia
echo [2] Toi da nhan duoc ma - nhap ma de tham gia
echo.
choice /c 12 /n /m "Chon 1 hoac 2: "
if errorlevel 3 goto done
if errorlevel 2 goto join
"%~dp0croc-demo.exe" --no-update-check call
goto done
:join
"%~dp0croc-demo.exe" --no-update-check call --join
:done
echo.
echo Cuoc goi da ket thuc.
pause
