[CmdletBinding()]
param(
    [string]$DataDirectory = (Join-Path $env:APPDATA 'WebGeminiCoding')
)

$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path -Parent $PSScriptRoot
$executable = Join-Path $projectRoot 'dist\webgemini.exe'
$oldToken = $env:NGROK_AUTHTOKEN

try {
    Set-Location -LiteralPath $projectRoot
    $DataDirectory = [System.IO.Path]::GetFullPath($DataDirectory)
    $goCommand = Get-Command go -CommandType Application -ErrorAction SilentlyContinue
    $needsBuild = -not (Test-Path -LiteralPath $executable -PathType Leaf)
    if (-not $needsBuild -and $goCommand) {
        $builtAt = (Get-Item -LiteralPath $executable).LastWriteTimeUtc
        $source = @(Get-ChildItem -LiteralPath (Join-Path $projectRoot 'cmd'), (Join-Path $projectRoot 'internal') -Recurse -File)
        $source += Get-Item -LiteralPath (Join-Path $projectRoot 'go.mod'), (Join-Path $projectRoot 'go.sum')
        $needsBuild = @($source | Where-Object { $_.LastWriteTimeUtc -gt $builtAt }).Count -gt 0
    }
    if ($needsBuild) {
        if (-not $goCommand) {
            throw '找不到项目程序。请先安装 Go 1.26.3 或更新版本，再双击 start.cmd。'
        }
        Write-Host '正在构建项目，请稍候……'
        New-Item -ItemType Directory -Path (Split-Path -Parent $executable) -Force | Out-Null
        & $goCommand.Source build -trimpath '-ldflags=-s -w' -o $executable ./cmd/webgemini
        if ($LASTEXITCODE -ne 0) {
            throw '项目构建失败。若程序已经运行，请先关闭原来的启动窗口，再重试。'
        }
    }

    $savedToken = $null
    $configPath = Join-Path $DataDirectory 'config.json'
    if (Test-Path -LiteralPath $configPath -PathType Leaf) {
        $savedConfig = Get-Content -LiteralPath $configPath -Raw -Encoding UTF8 | ConvertFrom-Json
        $savedToken = $savedConfig.tunnel.ngrok_token
    }
    if ([string]::IsNullOrWhiteSpace($env:NGROK_AUTHTOKEN) -and [string]::IsNullOrWhiteSpace($savedToken)) {
        Write-Host '首次启动需要 ngrok Authtoken，以后会自动使用已保存的设置。'
        Write-Host '获取地址：https://dashboard.ngrok.com/get-started/your-authtoken'
        $secureToken = Read-Host '请粘贴 Authtoken（输入内容不会显示）' -AsSecureString
        $tokenPointer = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($secureToken)
        try {
            $env:NGROK_AUTHTOKEN = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($tokenPointer).Trim()
        }
        finally {
            [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($tokenPointer)
            $secureToken.Dispose()
        }
        if ([string]::IsNullOrWhiteSpace($env:NGROK_AUTHTOKEN)) {
            throw 'Authtoken 不能为空。请重新运行 start.cmd。'
        }
    }

    Write-Host '正在准备 ngrok 和公网地址，随后自动启动项目。请保持此窗口打开，按 Ctrl+C 退出。'
    & $executable -data $DataDirectory -ngrok
    $result = $LASTEXITCODE
}
catch {
    Write-Host ('启动失败：' + $_.Exception.Message) -ForegroundColor Red
    $result = 1
}
finally {
    $env:NGROK_AUTHTOKEN = $oldToken
}
exit $result
