Set-StrictMode -Version 2.0
$ErrorActionPreference = "Stop"

function Resolve-HostTool {
    param(
        [Parameter(Mandatory = $true)][string]$Name,
        [string]$Hint = ""
    )
    $cmd = Get-Command $Name -ErrorAction SilentlyContinue
    if ($cmd) {
        if ($cmd.PSObject.Properties.Name -contains "Path" -and $cmd.Path) {
            return $cmd.Path
        }
        if ($cmd.PSObject.Properties.Name -contains "Source" -and $cmd.Source) {
            return $cmd.Source
        }
    }
    $msg = "Missing host prerequisite: '$Name' was not found on PATH."
    if ($Hint) { $msg += " $Hint" }
    $msg += " These scripts do not modify PATH, registry, or system settings."
    throw $msg
}

function Resolve-JdkTool {
    param([Parameter(Mandatory = $true)][string]$ToolName)

    $candidates = New-Object System.Collections.Generic.List[string]
    $javaHome = [Environment]::GetEnvironmentVariable("JAVA_HOME")
    if ($javaHome) {
        $candidates.Add((Join-Path $javaHome "bin\$ToolName"))
    }

    $roots = @(
        "C:\Program Files\Java",
        "C:\Program Files\Eclipse Adoptium",
        "C:\Program Files\AdoptOpenJDK",
        "C:\Program Files\Microsoft",
        "C:\Program Files\Zulu",
        "C:\Program Files\BellSoft"
    )
    foreach ($root in $roots) {
        if (-not (Test-Path -LiteralPath $root)) { continue }
        $direct = Join-Path $root "bin\$ToolName"
        if (Test-Path -LiteralPath $direct) { $candidates.Add($direct) }
        $dirs = @(Get-ChildItem -LiteralPath $root -Directory -ErrorAction SilentlyContinue | Sort-Object Name -Descending)
        foreach ($dir in $dirs) {
            $p = Join-Path $dir.FullName "bin\$ToolName"
            if (Test-Path -LiteralPath $p) { $candidates.Add($p) }
        }
    }

    $cmd = Get-Command $ToolName -ErrorAction SilentlyContinue
    if ($cmd -and $cmd.PSObject.Properties.Name -contains "Path" -and $cmd.Path) {
        $candidates.Add($cmd.Path)
    }
    if ($cmd -and $cmd.PSObject.Properties.Name -contains "Source" -and $cmd.Source) {
        $candidates.Add($cmd.Source)
    }

    foreach ($c in $candidates) {
        if (Test-Path -LiteralPath $c) {
            return [System.IO.Path]::GetFullPath($c)
        }
    }

    throw "Missing host prerequisite: JDK tool '$ToolName' was not found. Install JDK 21 (for example C:\Program Files\Java\jdk-21) or set JAVA_HOME. This script does not modify PATH or system settings."
}

function Invoke-Native {
    param(
        [Parameter(Mandatory = $true)][string]$FilePath,
        [string[]]$ArgumentList = @(),
        [string]$ErrorMessage = "Command failed"
    )
    $quoted = @()
    foreach ($arg in $ArgumentList) {
        if ($arg -match '[\s"]') {
            $quoted += ('"' + ($arg -replace '"', '\"') + '"')
        } else {
            $quoted += $arg
        }
    }
    $display = "$FilePath " + ($quoted -join " ")
    Write-Host ">> $display"
    & $FilePath @ArgumentList
    if ($LASTEXITCODE -ne 0) {
        throw "$ErrorMessage (exit code $LASTEXITCODE): $display"
    }
}

function Initialize-DebugKeystore {
    param([Parameter(Mandatory = $true)][string]$KeystorePath)

    if (Test-Path -LiteralPath $KeystorePath) {
        if ((Get-Item -LiteralPath $KeystorePath).Length -gt 0) {
            return
        }
        Remove-Item -LiteralPath $KeystorePath -Force
    }

    $keytool = Resolve-JdkTool -ToolName "keytool.exe"
    $parent = Split-Path -Parent $KeystorePath
    if (-not (Test-Path -LiteralPath $parent)) {
        New-Item -ItemType Directory -Force -Path $parent | Out-Null
    }
    Write-Host "[android] Generating local debug keystore: $KeystorePath"
    Invoke-Native -FilePath $keytool -ArgumentList @(
        "-genkeypair",
        "-keystore", $KeystorePath,
        "-storetype", "PKCS12",
        "-storepass", "android",
        "-keypass", "android",
        "-alias", "androiddebugkey",
        "-keyalg", "RSA",
        "-keysize", "2048",
        "-sigalg", "SHA256withRSA",
        "-validity", "10000",
        "-dname", "CN=Android Debug,O=Android,C=US"
    ) -ErrorMessage "Failed to generate debug keystore with JDK keytool"
}
