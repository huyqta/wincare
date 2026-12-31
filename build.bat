@echo off
rem Can cai Go 1.27 tro len: https://go.dev/dl/
go test ./core || exit /b 1
go build -trimpath -ldflags "-s -w -H windowsgui" -o WinCare.exe .
