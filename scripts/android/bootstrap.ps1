param(
    [string]$DevDir = ""
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
. (Join-Path $ScriptDir "common.ps1")

if (-not $DevDir) {
    $RepoRoot = [System.IO.Path]::GetFullPath((Join-Path $ScriptDir "..\.."))
    $DevDir = Join-Path $RepoRoot ".android-dev"
}
$DevDir = [System.IO.Path]::GetFullPath($DevDir)

# Pinned upstream artifacts.
$PlatformUrl = "https://dl.google.com/android/repository/platform-36_r02.zip"
$BuildToolsUrl = "https://dl.google.com/android/repository/build-tools_r36_windows.zip"
$NdkUrl = "https://dl.google.com/android/repository/android-ndk-r28c-windows.zip"
$OpusUrl = "https://downloads.xiph.org/releases/opus/opus-1.5.2.tar.gz"

$script:platformFiles = @(
    "android.jar",
    "build.prop",
    "framework.aidl",
    "sdk.properties",
    "source.properties"
)
$script:buildToolsFiles = @(
    "NOTICE.txt",
    "aapt2.exe",
    "apksigner.bat",
    "d8.bat",
    "libLLVM_android.dll",
    "libclang_android.dll",
    "libwinpthread-1.dll",
    "runtime.properties",
    "source.properties",
    "zipalign.exe",
    "lib/apksigner.jar",
    "lib/d8.jar"
)
$script:ndkRootFiles = @("NOTICE", "NOTICE.toolchain", "source.properties")
$script:ndkBinFiles = @(
    "clang.exe",
    "ld.lld.exe",
    "libwinpthread-1.dll",
    "libxml2.dll",
    "llvm-ar.exe",
    "llvm-nm.exe",
    "llvm-objcopy.exe",
    "llvm-ranlib.exe",
    "llvm-readelf.exe",
    "llvm-strip.exe",
    "x86_64-linux-android31-clang",
    "x86_64-linux-android31-clang.cmd",
    "aarch64-linux-android31-clang",
    "aarch64-linux-android31-clang.cmd"
)
$script:ndkClangLibFiles = @(
    "lib/clang/19/lib/linux/libclang_rt.builtins-x86_64-android.a",
    "lib/clang/19/lib/linux/libclang_rt.builtins-aarch64-android.a",
    "lib/clang/19/lib/linux/x86_64/libunwind.a",
    "lib/clang/19/lib/linux/aarch64/libunwind.a"
)
$script:abis = @(
    @{ Name = "x86_64"; Arch = "x86_64"; Triple = "x86_64-linux-android31" },
    @{ Name = "arm64"; Arch = "aarch64"; Triple = "aarch64-linux-android31" }
)

function Test-RequiredFiles {
    param(
        [string]$BaseDir,
        [string[]]$RelativePaths,
        [string]$Label
    )
    foreach ($rel in $RelativePaths) {
        $path = Join-Path $BaseDir $rel
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
            return $false
        }
        if ((Get-Item -LiteralPath $path).Length -le 0) {
            return $false
        }
    }
    return $true
}

function Test-PlatformReady {
    $dir = Join-Path $DevDir "sdk\platforms\android-36"
    if (-not (Test-RequiredFiles -BaseDir $dir -RelativePaths $script:platformFiles -Label "platform")) {
        return $false
    }
    return ((Get-Item -LiteralPath (Join-Path $dir "android.jar")).Length -gt 5000000)
}

function Test-BuildToolsReady {
    $dir = Join-Path $DevDir "sdk\build-tools\36.0.0"
    return (Test-RequiredFiles -BaseDir $dir -RelativePaths $script:buildToolsFiles -Label "build-tools")
}

function Test-NdkReady {
    $ndkRoot = Join-Path $DevDir "ndk"
    $prebuilt = Join-Path $ndkRoot "toolchains\llvm\prebuilt\windows-x86_64"
    if (-not (Test-RequiredFiles -BaseDir $ndkRoot -RelativePaths $script:ndkRootFiles -Label "ndk")) { return $false }
    $binRel = @()
    foreach ($f in $script:ndkBinFiles) { $binRel += "bin/$f" }
    if (-not (Test-RequiredFiles -BaseDir $prebuilt -RelativePaths $binRel -Label "ndk bin")) { return $false }
    $commonRel = @(
        "lib/clang/19/include/stddef.h",
        "sysroot/usr/include/jni.h",
        "sysroot/usr/include/stdint.h"
    )
    if (-not (Test-RequiredFiles -BaseDir $prebuilt -RelativePaths $commonRel -Label "ndk headers")) { return $false }
    $clangRel = @()
    foreach ($f in $script:ndkClangLibFiles) { $clangRel += $f }
    foreach ($abi in $script:abis) {
        $libDir = "sysroot/usr/lib/$($abi.Arch)-linux-android/31"
        $clangRel += "$libDir/libc.so"
        $clangRel += "$libDir/crtbegin_so.o"
        $clangRel += "$libDir/crtend_so.o"
        $clangRel += "$libDir/liblog.so"
        $clangRel += "$libDir/libm.so"
    }
    return (Test-RequiredFiles -BaseDir $prebuilt -RelativePaths $clangRel -Label "ndk libs")
}

function Test-OpusSourceReady {
    $src = Join-Path $DevDir "libopus"
    return (Test-RequiredFiles -BaseDir $src -RelativePaths @("CMakeLists.txt", "include/opus.h", "src/opus_encoder.c") -Label "libopus source")
}

function Test-OpusPrebuiltReady {
    foreach ($abi in $script:abis) {
        $lib = Join-Path $DevDir "libopus\prebuilt\$($abi.Name)\libopus.a"
        if (-not (Test-Path -LiteralPath $lib -PathType Leaf)) { return $false }
        if ((Get-Item -LiteralPath $lib).Length -lt 100000) { return $false }
    }
    return $true
}

function Expand-ZipEntries {
    param(
        [string]$ZipPath,
        [scriptblock]$Mapper
    )
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $count = 0
    $zip = [System.IO.Compression.ZipFile]::OpenRead($ZipPath)
    try {
        foreach ($entry in $zip.Entries) {
            if ($entry.FullName.EndsWith("/")) { continue }
            $destRel = & $Mapper $entry.FullName
            if ([string]::IsNullOrEmpty($destRel)) { continue }
            if ($destRel -match '(^|[\\/])\.\.([\\/]|$)' -or [System.IO.Path]::IsPathRooted($destRel)) {
                throw "Refusing unsafe zip entry path: $($entry.FullName)"
            }
            $dest = Join-Path $DevDir $destRel
            $parent = Split-Path -Parent $dest
            if (-not (Test-Path -LiteralPath $parent)) {
                New-Item -ItemType Directory -Force -Path $parent | Out-Null
            }
            [System.IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $dest, $true)
            $count++
        }
    } finally {
        $zip.Dispose()
    }
    if ($count -eq 0) {
        throw "No matching entries were extracted from $ZipPath"
    }
    Write-Host "[bootstrap] Extracted $count files from $(Split-Path -Leaf $ZipPath)"
}

function Get-Archive {
    param(
        [string]$Url,
        [string]$FileName
    )
    $dest = Join-Path $tmpDir $FileName
    if (Test-Path -LiteralPath $dest) { Remove-Item -LiteralPath $dest -Force }
    $curl = Resolve-HostTool -Name "curl.exe" -Hint "curl.exe is required to download toolchain archives (standard on Windows 10+)."
    Write-Host "[bootstrap] Downloading $Url"
    Invoke-Native -FilePath $curl -ArgumentList @("-fL", "--retry", "3", "--retry-delay", "2", "-sS", "-o", $dest, $Url) -ErrorMessage "Download failed for $Url"
    if (-not (Test-Path -LiteralPath $dest) -or (Get-Item -LiteralPath $dest).Length -eq 0) {
        throw "Download produced no file for $Url"
    }
    $mb = (Get-Item -LiteralPath $dest).Length / 1MB
    Write-Host ("[bootstrap] Downloaded {0:N1} MB" -f $mb)
    return $dest
}

function Ensure-Platform {
    if (Test-PlatformReady) {
        Write-Host "[bootstrap] SDK platform android-36 already present (skipping download)"
        return
    }
    Write-Host "[bootstrap] SDK platform android-36 missing or incomplete; bootstrapping from platform-36_r02.zip"
    $archive = Get-Archive -Url $PlatformUrl -FileName "platform-36_r02.zip"
    try {
        $mapper = {
            param([string]$name)
            $prefix = "android-36/"
            if ($name.StartsWith($prefix)) {
                $rel = $name.Substring($prefix.Length)
                if ($script:platformFiles -contains $rel) { return "sdk/platforms/android-36/$rel" }
            }
            return $null
        }
        Expand-ZipEntries -ZipPath $archive -Mapper $mapper
        if (-not (Test-PlatformReady)) {
            throw "SDK platform android-36 validation failed after extraction"
        }
    } finally {
        if (Test-Path -LiteralPath $archive) { Remove-Item -LiteralPath $archive -Force }
    }
}

function Ensure-BuildTools {
    if (Test-BuildToolsReady) {
        Write-Host "[bootstrap] SDK build-tools 36.0.0 already present (skipping download)"
        return
    }
    Write-Host "[bootstrap] SDK build-tools 36.0.0 missing or incomplete; bootstrapping from build-tools_r36_windows.zip"
    $archive = Get-Archive -Url $BuildToolsUrl -FileName "build-tools_r36_windows.zip"
    try {
        $mapper = {
            param([string]$name)
            $prefix = "android-16/"
            if ($name.StartsWith($prefix)) {
                $rel = $name.Substring($prefix.Length)
                if ($script:buildToolsFiles -contains $rel) { return "sdk/build-tools/36.0.0/$rel" }
            }
            return $null
        }
        Expand-ZipEntries -ZipPath $archive -Mapper $mapper
        if (-not (Test-BuildToolsReady)) {
            throw "SDK build-tools 36.0.0 validation failed after extraction"
        }
    } finally {
        if (Test-Path -LiteralPath $archive) { Remove-Item -LiteralPath $archive -Force }
    }
}

function Ensure-Ndk {
    if (Test-NdkReady) {
        Write-Host "[bootstrap] Trimmed Android NDK r28c already present (skipping download)"
        return
    }
    Write-Host "[bootstrap] Trimmed Android NDK r28c missing or incomplete; bootstrapping from android-ndk-r28c-windows.zip"
    $archive = Get-Archive -Url $NdkUrl -FileName "android-ndk-r28c-windows.zip"
    try {
        $mapper = {
            param([string]$name)
            $prefix = "android-ndk-r28c/"
            $prebuilt = "toolchains/llvm/prebuilt/windows-x86_64/"
            if (-not $name.StartsWith($prefix)) { return $null }
            $rel = $name.Substring($prefix.Length)
            if ($script:ndkRootFiles -contains $rel) { return "ndk/$rel" }
            $binPrefix = $prebuilt + "bin/"
            if ($rel.StartsWith($binPrefix)) {
                $file = $rel.Substring($binPrefix.Length)
                if ($script:ndkBinFiles -contains $file) { return "ndk/$rel" }
                return $null
            }
            if ($rel.StartsWith($prebuilt + "lib/clang/19/include/")) { return "ndk/$rel" }
            if ($rel.StartsWith($prebuilt)) {
                $prebuiltRel = $rel.Substring($prebuilt.Length)
                if ($script:ndkClangLibFiles -contains $prebuiltRel) {
                    return "ndk/$rel"
                }
            }
            if ($rel.StartsWith($prebuilt + "sysroot/usr/include/")) { return "ndk/$rel" }
            if ($rel -match "^toolchains/llvm/prebuilt/windows-x86_64/sysroot/usr/lib/(x86_64|aarch64)-linux-android/31/") {
                return "ndk/$rel"
            }
            return $null
        }
        Expand-ZipEntries -ZipPath $archive -Mapper $mapper
        if (-not (Test-NdkReady)) {
            throw "Trimmed Android NDK r28c validation failed after extraction"
        }
    } finally {
        if (Test-Path -LiteralPath $archive) { Remove-Item -LiteralPath $archive -Force }
    }
}

function Ensure-OpusSource {
    if (Test-OpusSourceReady) {
        Write-Host "[bootstrap] libopus 1.5.2 source already present (skipping download)"
        return
    }
    Write-Host "[bootstrap] libopus 1.5.2 source missing or incomplete; bootstrapping from opus-1.5.2.tar.gz"
    $archive = Get-Archive -Url $OpusUrl -FileName "opus-1.5.2.tar.gz"
    try {
        $tar = Resolve-HostTool -Name "tar.exe" -Hint "tar.exe is required to extract opus-1.5.2.tar.gz (ships with Windows 10 1803+ and Git for Windows)."
        $srcDir = Join-Path $DevDir "libopus"
        if (-not (Test-Path -LiteralPath $srcDir)) {
            New-Item -ItemType Directory -Force -Path $srcDir | Out-Null
        }
        # Use a relative archive path from libopus so GNU tar (Git for Windows)
        # does not mistake the C: drive prefix for a remote host.
        Push-Location $srcDir
        try {
            Invoke-Native -FilePath $tar -ArgumentList @("-xzf", "../tmp/opus-1.5.2.tar.gz", "--strip-components=1") -ErrorMessage "Failed to extract opus-1.5.2.tar.gz"
        } finally {
            Pop-Location
        }
        if (-not (Test-OpusSourceReady)) {
            throw "libopus 1.5.2 source validation failed after extraction"
        }
    } finally {
        if (Test-Path -LiteralPath $archive) { Remove-Item -LiteralPath $archive -Force }
    }
}

function Build-OpusAbi {
    param([hashtable]$Abi)

    $cmake = Resolve-HostTool -Name "cmake.exe" -Hint "CMake 3.16+ is required to build static libopus (for example C:\Program Files\CMake\bin)."
    $make = Resolve-HostTool -Name "mingw32-make.exe" -Hint "MinGW make (mingw32-make.exe) is required to build static libopus."
    $srcDir = Join-Path $DevDir "libopus"
    $buildDir = Join-Path $srcDir "build-$($Abi.Name)"
    if (Test-Path -LiteralPath $buildDir) {
        Remove-Item -LiteralPath $buildDir -Recurse -Force
    }
    New-Item -ItemType Directory -Force -Path $buildDir | Out-Null
    $toolchain = Join-Path $DevDir "toolchains-android-clang.cmake"

    Write-Host "[bootstrap] Configuring libopus 1.5.2 for $($Abi.Name) ($($Abi.Triple))"
    Invoke-Native -FilePath $cmake -ArgumentList @(
        "-S", $srcDir,
        "-B", $buildDir,
        "-G", "MinGW Makefiles",
        "-DCMAKE_MAKE_PROGRAM=$make",
        "-DCMAKE_TOOLCHAIN_FILE=$toolchain",
        "-DANDROID_ARCH=$($Abi.Arch)",
        "-DANDROID_TRIPLE=$($Abi.Triple)",
        "-DCMAKE_BUILD_TYPE=Release",
        "-DCMAKE_POSITION_INDEPENDENT_CODE=ON",
        "-DOPUS_BUILD_SHARED_LIBRARY=OFF",
        "-DOPUS_BUILD_TESTING=OFF",
        "-DOPUS_BUILD_PROGRAMS=OFF",
        "-DOPUS_DRED=OFF",
        "-DOPUS_OSCE=OFF",
        "-DOPUS_DNN_FLOAT_DEBUG=OFF",
        "-DOPUS_FORTIFY_SOURCE=ON",
        "-DOPUS_HARDENING=ON",
        "-DOPUS_STACK_PROTECTOR=ON"
    ) -ErrorMessage "CMake configure failed for libopus ($($Abi.Name))"

    $cacheText = Get-Content -LiteralPath (Join-Path $buildDir "CMakeCache.txt") -Raw
    if ($cacheText -notmatch 'CMAKE_C_FLAGS:STRING=.*-fPIC') {
        throw "libopus configure for $($Abi.Name) did not enable -fPIC; refusing to build a non-PIC static archive"
    }

    Write-Host "[bootstrap] Building static libopus.a for $($Abi.Name)"
    Invoke-Native -FilePath $cmake -ArgumentList @("--build", $buildDir, "--config", "Release", "--parallel") -ErrorMessage "CMake build failed for libopus ($($Abi.Name))"

    $built = Join-Path $buildDir "libopus.a"
    if (-not (Test-Path -LiteralPath $built -PathType Leaf) -or ((Get-Item -LiteralPath $built).Length -lt 100000)) {
        throw "libopus build for $($Abi.Name) did not produce a valid $built"
    }
    $destDir = Join-Path $DevDir "libopus\prebuilt\$($Abi.Name)"
    New-Item -ItemType Directory -Force -Path $destDir | Out-Null
    Copy-Item -LiteralPath $built -Destination (Join-Path $destDir "libopus.a") -Force
    Remove-Item -LiteralPath $buildDir -Recurse -Force
    Write-Host "[bootstrap] Installed libopus.a for $($Abi.Name) at libopus/prebuilt/$($Abi.Name)/libopus.a"
}

function Test-OpusPrebuiltSymbols {
    $nm = Join-Path $DevDir "ndk\toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-nm.exe"
    foreach ($abi in $script:abis) {
        $lib = Join-Path $DevDir "libopus\prebuilt\$($abi.Name)\libopus.a"
        $out = & $nm --defined-only $lib 2>&1
        if ($LASTEXITCODE -ne 0) {
            throw "llvm-nm failed while validating $lib"
        }
        $text = ($out | Out-String)
        if ($text -notmatch '(?m)^\S+ T opus_encode\r?$' -or $text -notmatch '(?m)^\S+ T opus_get_version_string\r?$') {
            throw "libopus archive $lib is missing required opus_encode/opus_get_version_string symbols"
        }
    }
}

function Test-ToolchainProbes {
    $clang = Join-Path $DevDir "ndk\toolchains\llvm\prebuilt\windows-x86_64\bin\clang.exe"
    $versionOut = & $clang --version 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "NDK clang.exe failed to run: $clang"
    }
    Write-Host ("[bootstrap] NDK clang: " + (@($versionOut)[0]))

    $probeDir = Join-Path $tmpDir "probe"
    New-Item -ItemType Directory -Force -Path $probeDir | Out-Null
    $probeC = Join-Path $probeDir "probe.c"
    $probeLines = @(
        "#include <jni.h>",
        "#include <stdint.h>",
        "int dbasr_probe(void) { return JNI_VERSION_1_6; }"
    )
    Set-Content -LiteralPath $probeC -Value $probeLines -Encoding ASCII

    $binDir = Join-Path $DevDir "ndk\toolchains\llvm\prebuilt\windows-x86_64\bin"
    $sysroot = Join-Path $DevDir "ndk\toolchains\llvm\prebuilt\windows-x86_64\sysroot"
    foreach ($abi in $script:abis) {
        $wrapper = Join-Path $binDir "$($abi.Triple)-clang.cmd"
        $probeSo = Join-Path $probeDir "probe-$($abi.Name).so"
        Invoke-Native -FilePath $wrapper -ArgumentList @(
            "--sysroot=$sysroot",
            "-fPIC",
            "-shared",
            "-Wl,-z,max-page-size=16384",
            "-Wl,-z,common-page-size=16384",
            "-o", $probeSo,
            $probeC
        ) -ErrorMessage "NDK clang probe failed for $($abi.Triple); the trimmed NDK is incomplete or incompatible"
        if (-not (Test-Path -LiteralPath $probeSo -PathType Leaf) -or ((Get-Item -LiteralPath $probeSo).Length -le 0)) {
            throw "NDK clang probe produced no output for $($abi.Triple)"
        }
        Write-Host "[bootstrap] clang/jni.h/sysroot probe OK for $($abi.Triple)"
    }
}

# Preflight only the host tools that this run actually needs, so missing
# prerequisites fail clearly before any large download starts.
if ((-not (Test-PlatformReady)) -or (-not (Test-BuildToolsReady)) -or (-not (Test-NdkReady)) -or (-not (Test-OpusSourceReady))) {
    Resolve-HostTool -Name "curl.exe" -Hint "curl.exe is required to download toolchain archives (standard on Windows 10+)." | Out-Null
}
if (-not (Test-OpusSourceReady)) {
    Resolve-HostTool -Name "tar.exe" -Hint "tar.exe is required to extract opus-1.5.2.tar.gz (ships with Windows 10 1803+ and Git for Windows)." | Out-Null
}
if (-not (Test-OpusPrebuiltReady)) {
    Resolve-HostTool -Name "cmake.exe" -Hint "CMake 3.16+ is required to build static libopus (for example C:\Program Files\CMake\bin)." | Out-Null
    Resolve-HostTool -Name "mingw32-make.exe" -Hint "MinGW make (mingw32-make.exe) is required to build static libopus." | Out-Null
}
if (-not (Test-Path -LiteralPath (Join-Path $DevDir "keystore\debug.keystore"))) {
    Resolve-JdkTool -ToolName "keytool.exe" | Out-Null
}

# Create the local directory layout and run everything with temporary files inside it.
if (-not (Test-Path -LiteralPath $DevDir)) {
    New-Item -ItemType Directory -Force -Path $DevDir | Out-Null
}
foreach ($sub in @("gopath", "gomodcache", "gocache", "keystore", "out")) {
    $p = Join-Path $DevDir $sub
    if (-not (Test-Path -LiteralPath $p)) {
        New-Item -ItemType Directory -Force -Path $p | Out-Null
    }
}
$tmpDir = Join-Path $DevDir "tmp"
if (Test-Path -LiteralPath $tmpDir) {
    Remove-Item -LiteralPath $tmpDir -Recurse -Force
}
New-Item -ItemType Directory -Force -Path $tmpDir | Out-Null

try {
    $toolchainTemplate = Join-Path $ScriptDir "cmake-toolchain.cmake"
    $toolchainDest = Join-Path $DevDir "toolchains-android-clang.cmake"
    Copy-Item -LiteralPath $toolchainTemplate -Destination $toolchainDest -Force
    Write-Host "[bootstrap] Local toolchain root: $DevDir"

    Ensure-Platform
    Ensure-BuildTools
    Ensure-Ndk
    Ensure-OpusSource

    foreach ($abi in $script:abis) {
        $existing = Join-Path $DevDir "libopus\prebuilt\$($abi.Name)\libopus.a"
        if ((Test-Path -LiteralPath $existing -PathType Leaf) -and ((Get-Item -LiteralPath $existing).Length -ge 100000)) {
            Write-Host "[bootstrap] libopus.a for $($abi.Name) already present (skipping build)"
        } else {
            Build-OpusAbi -Abi $abi
        }
    }
    # Remove stale CMake build trees left by older manual builds once prebuilt libs are valid.
    foreach ($abi in $script:abis) {
        $stale = Join-Path $DevDir "libopus\build-$($abi.Name)"
        if (Test-Path -LiteralPath $stale) {
            Remove-Item -LiteralPath $stale -Recurse -Force
            Write-Host "[bootstrap] Removed stale libopus build directory: libopus/build-$($abi.Name)"
        }
    }
    if (-not (Test-OpusPrebuiltReady)) {
        throw "libopus prebuilt static libraries are missing after build"
    }
    Test-OpusPrebuiltSymbols

    Initialize-DebugKeystore -KeystorePath (Join-Path $DevDir "keystore\debug.keystore")
    Test-ToolchainProbes

    Write-Host "[bootstrap] Local Android toolchain ready under $DevDir"
} finally {
    if (Test-Path -LiteralPath $tmpDir) {
        Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
