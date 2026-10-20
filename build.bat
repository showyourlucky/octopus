@echo off
chcp 65001 >nul
setlocal enabledelayedexpansion

REM =============================================================================
REM 路径初始化
REM =============================================================================

REM 获取脚本所在目录，并兼容从项目根目录或 scripts 目录执行。
set "SCRIPT_DIR=%~dp0"
set "SCRIPT_DIR=%SCRIPT_DIR:~0,-1%"

for %%i in ("%SCRIPT_DIR%") do set "PARENT_DIR=%%~dpi"
set "PARENT_DIR=%PARENT_DIR:~0,-1%"

echo %SCRIPT_DIR% | findstr /C:"scripts" >nul
if %errorlevel%==0 (
    cd /d "%PARENT_DIR%"
    set "PROJECT_ROOT=%PARENT_DIR%"
) else (
    cd /d "%SCRIPT_DIR%"
    set "PROJECT_ROOT=%SCRIPT_DIR%"
)

if not exist "go.mod" (
    echo [错误] 未找到 go.mod 文件
    echo [错误] 请确保脚本在项目根目录或 scripts 目录下运行
    echo [错误] 当前目录: %CD%
    exit /b 1
)

if not exist "main.go" (
    echo [错误] 未找到 main.go 文件
    echo [错误] 请确保脚本在项目根目录或 scripts 目录下运行
    echo [错误] 当前目录: %CD%
    exit /b 1
)

REM =============================================================================
REM 构建配置
REM =============================================================================

set "APP_NAME=octopus"
set "OUTPUT_DIR=build"
set "WEB_DIR=web"
set "STATIC_DIR=static"

for /f "delims=" %%i in ('git describe --tags --abbrev=0 2^>nul') do set "GIT_VERSION=%%i"
if "%GIT_VERSION%"=="" set "GIT_VERSION=dev"

for /f "delims=" %%i in ('git rev-parse --short HEAD 2^>nul') do set "COMMIT_ID=%%i"
if "%COMMIT_ID%"=="" set "COMMIT_ID=unknown"

set "LDFLAGS=-s -w"

REM =============================================================================
REM 通用日志函数
REM =============================================================================

goto :main

:log_info
echo [信息] %~1
exit /b 0

:log_success
echo [成功] %~1
exit /b 0

:log_error
echo [错误] %~1
exit /b 1

:log_step
echo.
echo ========================================
echo %~1
echo ========================================
exit /b 0

REM =============================================================================
REM 构建函数
REM =============================================================================

:check_commands
call :log_step "检查必需命令"

where go >nul 2>&1
if errorlevel 1 (
    call :log_error "Go 未安装或不在 PATH 中"
    exit /b 1
)
call :log_success "Go 可用"

where node >nul 2>&1
if errorlevel 1 (
    call :log_error "Node.js 未安装或不在 PATH 中"
    exit /b 1
)
call :log_success "Node.js 可用"

where pnpm >nul 2>&1
if errorlevel 1 (
    call :log_error "pnpm 未安装或不在 PATH 中"
    exit /b 1
)
call :log_success "pnpm 可用"

exit /b 0

:prepare_environment
call :log_step "准备构建环境"

if not exist "%OUTPUT_DIR%" (
    mkdir "%OUTPUT_DIR%"
    call :log_success "已创建输出目录: %OUTPUT_DIR%"
) else (
    call :log_success "输出目录已存在: %OUTPUT_DIR%"
)

if not exist "%OUTPUT_DIR%\bin" mkdir "%OUTPUT_DIR%\bin"

call :log_info "整理 Go 模块"
go mod tidy >nul 2>&1
if errorlevel 1 (
    call :log_error "go mod tidy 执行失败"
    exit /b 1
)

call :log_success "构建环境准备完成"
exit /b 0

:update_price
call :log_step "更新价格数据"

REM python scripts\updatePrice.py
@REM if errorlevel 1 (
@REM     call :log_error "价格数据更新失败"
@REM     exit /b 1
@REM )

call :log_success "价格数据更新完成"
exit /b 0

:build_binary
setlocal
set "target_os=%~1"
set "target_arch=%~2"

if "%target_os%"=="" set "target_os=windows"
if "%target_arch%"=="" set "target_arch=amd64"

set "target_output_file=%OUTPUT_DIR%\bin\%APP_NAME%"
if /i "%target_os%"=="windows" set "target_output_file=%target_output_file%.exe"

call :log_info "构建目标: %target_os%/%target_arch%"
echo [CMD] GOOS=%target_os% GOARCH=%target_arch% CGO_ENABLED=0 go build -o %target_output_file% -ldflags="%LDFLAGS%" -tags=jsoniter .
echo.

set "GOOS=%target_os%"
set "GOARCH=%target_arch%"
set "CGO_ENABLED=0"

go build -o "%target_output_file%" -ldflags="%LDFLAGS%" -tags=jsoniter .
if errorlevel 1 (
    endlocal
    call :log_error "go build 执行失败"
    exit /b 1
)

if not exist "%target_output_file%" (
    endlocal
    call :log_error "go build 后未找到产物"
    exit /b 1
)

set "build_result=%target_os%/%target_arch%"
set "build_output=%target_output_file%"
endlocal & set "build_result=%build_result%" & set "build_output=%build_output%"
call :log_success "已构建 %build_result% 到 %build_output%"
exit /b 0

:validate_build_target
setlocal
set "target_os=%~1"
set "target_arch=%~2"

if /i "%target_os%"=="windows" (
    if /i "%target_arch%"=="amd64" (
        endlocal
        exit /b 0
    )
    endlocal
    call :log_error "Windows 仅支持 amd64"
    exit /b 1
)

if /i "%target_os%"=="linux" (
    if /i "%target_arch%"=="arm64" (
        endlocal
        exit /b 0
    )
    endlocal
    call :log_error "Linux 仅支持 arm64"
    exit /b 1
)

endlocal
call :log_error "仅支持 windows 和 linux"
exit /b 1

:select_frontend_build
if /i "%BUILD_FRONTEND%"=="Y" (
    echo.
    call :log_info "前端构建选项: %BUILD_FRONTEND%"
    exit /b 0
)
if /i "%BUILD_FRONTEND%"=="N" (
    echo.
    call :log_info "前端构建选项: %BUILD_FRONTEND%"
    exit /b 0
)

set "BUILD_FRONTEND=Y"
set "frontend_input="
set /p "frontend_input=是否构建前端? [Y/n]: "
if /i "%frontend_input%"=="N" (
    set "BUILD_FRONTEND=N"
) else (
    set "BUILD_FRONTEND=Y"
)
echo.
call :log_info "前端构建选项: %BUILD_FRONTEND%"
exit /b 0

REM =============================================================================
REM 入口流程
REM =============================================================================

:show_menu
cls
echo ========================================
echo   %APP_NAME% 构建工具
echo   版本: %GIT_VERSION% (%COMMIT_ID%)
echo ========================================
echo.
echo 请选择构建选项:
echo.
echo   1. 构建 Windows AMD64
echo   2. 构建 Linux ARM64
echo   3. 发布构建 (Windows AMD64 + Linux ARM64)
echo   0. 退出
echo.
REM 使用 set /p 做显式输入解析，避免 choice 在当前终端环境下分支误判。
set "menu_choice="
set /p "menu_choice=请输入选项 [1/2/3/0]: "
echo.

if "%menu_choice%"=="0" goto :exit_script
if "%menu_choice%"=="3" goto :execute_release
if "%menu_choice%"=="2" (
    set "build_os=linux"
    set "build_arch=arm64"
    set "build_name=Linux ARM64"
    goto :execute_build
)
if "%menu_choice%"=="1" (
    set "build_os=windows"
    set "build_arch=amd64"
    set "build_name=Windows AMD64"
    goto :execute_build
)

echo.
echo [错误] 无效选项
timeout /t 2 >nul
goto :show_menu

:execute_build
cls
call :log_step "开始构建 %build_name%"

call :select_frontend_build

call :check_commands
if errorlevel 1 goto :menu_return

call :prepare_environment
if errorlevel 1 goto :menu_return

call :build_frontend
if errorlevel 1 goto :menu_return

call :update_price
if errorlevel 1 goto :menu_return

call :log_step "构建二进制文件"
call :build_binary %build_os% %build_arch%
if errorlevel 1 goto :menu_return

call :log_step "构建完成"
call :log_success "构建产物已生成到 %OUTPUT_DIR%\bin"
goto :menu_return

:build_frontend
setlocal
call :log_step "构建前端"

if /i "%BUILD_FRONTEND%"=="N" (
    call :log_info "跳过前端编译，保留并复制现有前端产物"
    call :log_info "复用现有 web\out，旧 API 基础地址可能已写入静态文件"
    endlocal
    goto :copy_frontend_output
)

if not exist "%WEB_DIR%" (
    call :log_error "未找到 Web 目录: %WEB_DIR%"
    endlocal
    exit /b 1
)

cd /d "%WEB_DIR%"

call :log_info "安装前端依赖"
call pnpm install
if errorlevel 1 (
    call :log_error "pnpm install 执行失败"
    cd /d "%PROJECT_ROOT%"
    endlocal
    exit /b 1
)
call :log_success "前端依赖安装完成"

call :log_info "执行前端构建"
set "NEXT_PUBLIC_APP_VERSION=%GIT_VERSION%"
set "NEXT_PUBLIC_API_BASE_URL="
call pnpm run build
if errorlevel 1 (
    call :log_error "pnpm run build 执行失败"
    cd /d "%PROJECT_ROOT%"
    endlocal
    exit /b 1
)
call :log_success "前端构建完成"

cd /d "%PROJECT_ROOT%"
endlocal

:copy_frontend_output
call :log_info "复制前端产物到 static"
if exist "%STATIC_DIR%\out" (
    rmdir /s /q "%STATIC_DIR%\out"
)

if not exist "%WEB_DIR%\out" (
    call :log_error "未找到前端产物: %WEB_DIR%\out"
    exit /b 1
)

xcopy /E /I /Y /Q "%WEB_DIR%\out" "%STATIC_DIR%\out" >nul
if errorlevel 1 (
    call :log_error "复制前端产物失败"
    exit /b 1
)

call :log_success "前端产物已复制到 static\out"
exit /b 0

:execute_release
cls
call :log_step "开始发布构建"

call :select_frontend_build

call :check_commands
if errorlevel 1 goto :menu_return

call :prepare_environment
if errorlevel 1 goto :menu_return

call :build_frontend
if errorlevel 1 goto :menu_return

call :update_price
if errorlevel 1 goto :menu_return

call :log_step "构建发布二进制文件"
call :build_binary windows amd64
if errorlevel 1 goto :menu_return
call :build_binary linux arm64
if errorlevel 1 goto :menu_return

call :log_step "构建完成"
call :log_success "构建产物已生成到 %OUTPUT_DIR%\bin"
goto :menu_return

:menu_return
echo.
echo 按任意键返回菜单...
pause >nul
goto :show_menu

:exit_script
echo.
call :log_info "已退出构建脚本"
exit /b 0

:main
set "command=%~1"

if "%command%"=="" goto :show_menu

if "%command%"=="help" goto :show_usage_cli
if "%command%"=="-h" goto :show_usage_cli
if "%command%"=="--help" goto :show_usage_cli

call :log_step "开始构建 %APP_NAME% %GIT_VERSION% (%COMMIT_ID%)"

call :check_commands
if errorlevel 1 exit /b 1

call :prepare_environment
if errorlevel 1 exit /b 1

call :select_frontend_build

call :build_frontend
if errorlevel 1 exit /b 1

call :update_price
if errorlevel 1 exit /b 1

if "%command%"=="build" (
    set "os=%~2"
    set "arch=%~3"

    if "!os!"=="" set "os=windows"
    if "!arch!"=="" set "arch=amd64"

    call :validate_build_target "!os!" "!arch!"
    if errorlevel 1 exit /b 1

    call :log_step "构建二进制文件"
    call :build_binary !os! !arch!
    if errorlevel 1 exit /b 1

    call :log_step "构建完成"
    call :log_success "构建产物已生成到 %OUTPUT_DIR%\bin"
) else if "%command%"=="release" (
    call :log_step "构建发布二进制文件"

    call :build_binary windows amd64
    if errorlevel 1 exit /b 1
    call :build_binary linux arm64
    if errorlevel 1 exit /b 1

    call :log_step "构建完成"
    call :log_success "构建产物已生成到 %OUTPUT_DIR%\bin"
) else (
    call :log_error "未知命令: %command%"
    goto :show_usage_cli
)

exit /b 0

:show_usage_cli
echo 用法: %~nx0 [command] [os] [arch]
echo.
echo 命令:
echo   build [os] [arch]    构建单个目标
echo   release              构建 Windows AMD64 和 Linux ARM64
echo   help                 显示帮助信息
echo.
echo 前端选项:
echo   所有模式都会在前端构建开始前询问是否构建前端。
echo   输入 n 或 N 跳过前端构建。
echo.
echo 支持目标:
echo   windows amd64
echo   linux arm64
echo.
echo 示例:
echo   %~nx0 build
echo   %~nx0 build windows amd64
echo   %~nx0 build linux arm64
echo   %~nx0 release
echo.
echo 提示: 不带参数运行 %~nx0 可进入菜单模式
exit /b 0
