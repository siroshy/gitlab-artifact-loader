@echo off
setlocal EnableExtensions DisableDelayedExpansion

pushd "%~dp0" || exit /b 1
set "CGO_ENABLED=1"
set "GOOS=windows"
go build -tags migrated_fynedo -ldflags=-H=windowsgui -o gitlab-artifact-loader.exe .
set "build_exit_code=%errorlevel%"
popd
exit /b %build_exit_code%
