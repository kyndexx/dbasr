@echo off
REM ============================================
REM  豆包输入法 ASR - 纯 Go 构建（零依赖）
REM  不需要 CGO / MinGW / opus 头文件
REM ============================================

set CGO_ENABLED=0
go build -trimpath -ldflags "-H=windowsgui -s -w" -o doubaoime.exe ./cmd/tray/...
echo Build complete: doubaoime.exe
