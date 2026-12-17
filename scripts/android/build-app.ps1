param(
    [string]$DevDir = "",
    [switch]$KeepWork
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
. (Join-Path $ScriptDir "common.ps1")

$RepoRoot = [System.IO.Path]::GetFullPath((Join-Path $ScriptDir "..\.."))
if (-not $DevDir) {
    $DevDir = Join-Path $RepoRoot ".android-dev"
}
$DevDir = [System.IO.Path]::GetFullPath($DevDir)

$AppDir = Join-Path $RepoRoot "android\app"
$Manifest = Join-Path $AppDir "AndroidManifest.xml"
$ResDir = Join-Path $AppDir "res"
$JavaSrcDir = Join-Path $AppDir "src"
$BridgeDir = Join-Path $RepoRoot "android\bridge"
$RootGoMod = Join-Path $RepoRoot "go.mod"

$AndroidJar = Join-Path $DevDir "sdk\platforms\android-36\android.jar"
$BuildToolsDir = Join-Path $DevDir "sdk\build-tools\36.0.0"
$Aapt2 = Join-Path $BuildToolsDir "aapt2.exe"
$Zipalign = Join-Path $BuildToolsDir "zipalign.exe"
$D8Jar = Join-Path $BuildToolsDir "lib\d8.jar"
$ApksignerJar = Join-Path $BuildToolsDir "lib\apksigner.jar"

$NdkBin = Join-Path $DevDir "ndk\toolchains\llvm\prebuilt\windows-x86_64\bin"
$Readelf = Join-Path $NdkBin "llvm-readelf.exe"
$LlvmAr = Join-Path $NdkBin "llvm-ar.exe"
$OpusInclude = Join-Path $DevDir "libopus\include"
$OpusPrebuilt = Join-Path $DevDir "libopus\prebuilt"
$Keystore = Join-Path $DevDir "keystore\debug.keystore"
$OutDir = Join-Path $DevDir "out\app"
$WorkDir = Join-Path $OutDir "work"
$FinalApk = Join-Path $OutDir "doubaoime-android.apk"

$Abis = @(
    @{ OpusDir = "x86_64"; ApkDir = "x86_64"; GoArch = "amd64"; Triple = "x86_64-linux-android31" },
    @{ OpusDir = "arm64"; ApkDir = "arm64-v8a"; GoArch = "arm64"; Triple = "aarch64-linux-android31" }
)

function Assert-PrerequisiteFile {
    param([string]$Path, [string]$What)
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "Missing $What at $Path. Run scripts/android/bootstrap.ps1 first to restore the local toolchain."
    }
}

function Assert-PrerequisiteDir {
    param([string]$Path, [string]$What)
    if (-not (Test-Path -LiteralPath $Path -PathType Container)) {
        throw "Missing $What directory at $Path."
    }
}

function Get-ApkZipEntries {
    param([Parameter(Mandatory = $true)][string]$Path)

    # Parse the ZIP central directory directly because .NET Framework
    # ZipArchiveEntry does not expose the compression method.
    $fs = [System.IO.File]::OpenRead($Path)
    try {
        $br = New-Object System.IO.BinaryReader($fs)
        try {
            $len = [long]$fs.Length
            if ($len -lt 22) { throw "ZIP file is too small: $Path" }
            $tailLen = [int][Math]::Min($len, 65557)
            $fs.Position = $len - $tailLen
            $tail = $br.ReadBytes($tailLen)
            $eocd = -1
            for ($i = $tail.Length - 22; $i -ge 0; $i--) {
                if ($tail[$i] -eq 0x50 -and $tail[$i + 1] -eq 0x4B -and $tail[$i + 2] -eq 0x05 -and $tail[$i + 3] -eq 0x06) {
                    $eocd = $i
                    break
                }
            }
            if ($eocd -lt 0) {
                throw "ZIP end-of-central-directory record not found in $Path"
            }
            $entryCount = [BitConverter]::ToUInt16($tail, $eocd + 10)
            $cdOffset = [BitConverter]::ToUInt32($tail, $eocd + 16)
            if ($entryCount -eq 0xFFFF -or $cdOffset -eq 0xFFFFFFFF) {
                throw "ZIP64 APK is not supported by the verification parser: $Path"
            }
            $fs.Position = [long]$cdOffset
            $entries = New-Object System.Collections.Generic.List[object]
            for ($n = 0; $n -lt $entryCount; $n++) {
                $sig = $br.ReadUInt32()
                if ($sig -ne 0x02014b50) {
                    throw "Invalid ZIP central directory signature in $Path at entry $n"
                }
                $null = $br.ReadUInt16() # version made by
                $null = $br.ReadUInt16() # version needed to extract
                $null = $br.ReadUInt16() # general purpose flags
                $method = $br.ReadUInt16()
                $null = $br.ReadUInt16() # modification time
                $null = $br.ReadUInt16() # modification date
                $null = $br.ReadUInt32() # crc32
                $compressedSize = $br.ReadUInt32()
                $uncompressedSize = $br.ReadUInt32()
                $nameLen = $br.ReadUInt16()
                $extraLen = $br.ReadUInt16()
                $commentLen = $br.ReadUInt16()
                $null = $br.ReadUInt16() # disk number start
                $null = $br.ReadUInt16() # internal file attributes
                $null = $br.ReadUInt32() # external file attributes
                $null = $br.ReadUInt32() # relative offset of local header
                $nameBytes = $br.ReadBytes($nameLen)
                if ($extraLen -gt 0) { $null = $br.ReadBytes($extraLen) }
                if ($commentLen -gt 0) { $null = $br.ReadBytes($commentLen) }
                $entries.Add([pscustomobject]@{
                    Name = [System.Text.Encoding]::UTF8.GetString($nameBytes)
                    Method = [int]$method
                    CompressedSize = [long]$compressedSize
                    UncompressedSize = [long]$uncompressedSize
                })
            }
            return $entries
        } finally {
            $br.Dispose()
        }
    } finally {
        $fs.Dispose()
    }
}

function Assert-ElfChecks {
    param([string]$SoPath, [string]$Label)

    $out = & $Readelf -l $SoPath 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "llvm-readelf -l failed for $SoPath"
    }
    $loadCount = 0
    foreach ($line in @($out)) {
        $text = [string]$line
        if ($text -match '^\s*LOAD\s+') {
            $parts = @($text.Trim() -split '\s+')
            $align = $parts[$parts.Length - 1].ToLowerInvariant()
            $loadCount++
            if ($align -ne '0x4000') {
                throw "$Label has PT_LOAD p_align=$align (expected 0x4000) in $SoPath"
            }
        }
    }
    if ($loadCount -eq 0) {
        throw "$Label has no PT_LOAD segments: $SoPath"
    }

    $dyn = & $Readelf -d $SoPath 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "llvm-readelf -d failed for $SoPath"
    }
    $needed = @()
    foreach ($line in @($dyn)) {
        $text = [string]$line
        if ($text -match 'TEXTREL') {
            throw "$Label contains DT_TEXTREL (non-PIC objects were linked): $SoPath"
        }
        if ($text -match 'NEEDED.*\[([^\]]+)\]') {
            $needed += $Matches[1]
        }
    }
    if ($needed -contains 'libopus.so') {
        throw "$Label dynamically depends on libopus.so; expected the static libopus.a to be linked in"
    }
    Write-Host ("[verify] {0}: {1} PT_LOAD segments, all p_align=0x4000; NEEDED=[{2}]" -f $Label, $loadCount, ($needed -join ", "))
}

# Host prerequisites.
$GoExe = Resolve-HostTool -Name "go.exe" -Hint "Go 1.26.4 is required for the c-shared JNI build."
$goVersionOut = & $GoExe version 2>&1
if ($LASTEXITCODE -ne 0) {
    throw "Failed to run 'go version': $GoExe"
}
$goVersionLine = [string](@($goVersionOut)[0])
if ($goVersionLine -notmatch 'go(\d+)\.(\d+)') {
    throw "Unrecognized Go version output: $goVersionLine"
}
$goMajor = [int]$Matches[1]
$goMinor = [int]$Matches[2]
if ($goMajor -lt 1 -or ($goMajor -eq 1 -and $goMinor -lt 24)) {
    throw "Go 1.24+ is required (tested with Go 1.26.4); found: $goVersionLine"
}
Write-Host "[app] Go: $goVersionLine"

$JavacExe = Resolve-JdkTool -ToolName "javac.exe"
$JavaExe = Resolve-JdkTool -ToolName "java.exe"

# App and bridge sources must exist before creating any build output.
if (-not (Test-Path -LiteralPath $Manifest -PathType Leaf)) {
    throw "Android app manifest not found: $Manifest"
}
Assert-PrerequisiteDir -Path $ResDir -What "Android app res"
Assert-PrerequisiteDir -Path $JavaSrcDir -What "Android app Java source"
Assert-PrerequisiteFile -Path $RootGoMod -What "repository root go.mod for the Android Go bridge"
Assert-PrerequisiteDir -Path $BridgeDir -What "Android Go bridge source (android/bridge)"
if (@(Get-ChildItem -LiteralPath $ResDir -Recurse -File).Count -eq 0) {
    throw "Android app res directory is empty: $ResDir"
}
if (@(Get-ChildItem -LiteralPath $JavaSrcDir -Recurse -Filter "*.java" -File).Count -eq 0) {
    throw "No Java sources found under android/app/src: $JavaSrcDir"
}
if (@(Get-ChildItem -LiteralPath $BridgeDir -Filter "*.go" -File).Count -eq 0) {
    throw "No Go bridge sources found under android/bridge: $BridgeDir"
}
Assert-PrerequisiteFile -Path (Join-Path $BridgeDir "jni.c") -What "Android Go bridge JNI source (android/bridge/jni.c)"

# Local toolchain validation (never downloads; bootstrap.ps1 owns toolchain downloads).
if (-not (Test-Path -LiteralPath $DevDir -PathType Container)) {
    throw "Local toolchain directory not found: $DevDir. Run scripts/android/bootstrap.ps1 first."
}
Assert-PrerequisiteFile -Path $AndroidJar -What "Android platform 36 android.jar"
Assert-PrerequisiteFile -Path $Aapt2 -What "build-tools aapt2.exe"
Assert-PrerequisiteFile -Path $Zipalign -What "build-tools zipalign.exe"
Assert-PrerequisiteFile -Path $D8Jar -What "build-tools lib/d8.jar"
Assert-PrerequisiteFile -Path $ApksignerJar -What "build-tools lib/apksigner.jar"
Assert-PrerequisiteFile -Path $Readelf -What "NDK llvm-readelf.exe"
Assert-PrerequisiteFile -Path $LlvmAr -What "NDK llvm-ar.exe"
Assert-PrerequisiteFile -Path (Join-Path $OpusInclude "opus.h") -What "libopus include/opus.h"
foreach ($abi in $Abis) {
    Assert-PrerequisiteFile -Path (Join-Path $NdkBin "$($abi.Triple)-clang.cmd") -What "NDK clang wrapper $($abi.Triple)-clang.cmd"
    Assert-PrerequisiteFile -Path (Join-Path $OpusPrebuilt "$($abi.OpusDir)\libopus.a") -What "static libopus.a for $($abi.OpusDir)"
}

Write-Host "[app] Toolchain root: $DevDir"
Initialize-DebugKeystore -KeystorePath $Keystore

if (-not (Test-Path -LiteralPath $OutDir)) {
    New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
}
try {
if (Test-Path -LiteralPath $WorkDir) {
    Remove-Item -LiteralPath $WorkDir -Recurse -Force
}
if (Test-Path -LiteralPath $FinalApk) {
    Remove-Item -LiteralPath $FinalApk -Force
}
foreach ($sub in @("res", "gen", "classes", "dex", "lib\x86_64", "lib\arm64-v8a", "gotmp")) {
    New-Item -ItemType Directory -Force -Path (Join-Path $WorkDir $sub) | Out-Null
}

# Step 1: aapt2 compile + link the real app resources and manifest.
$ResZip = Join-Path $WorkDir "res.zip"
Invoke-Native -FilePath $Aapt2 -ArgumentList @(
    "compile", "--dir", $ResDir, "-o", $ResZip
) -ErrorMessage "aapt2 compile failed for android/app/res"
Assert-PrerequisiteFile -Path $ResZip -What "aapt2 compiled resource archive"

$BaseApk = Join-Path $WorkDir "base.apk"
$GenDir = Join-Path $WorkDir "gen"
Invoke-Native -FilePath $Aapt2 -ArgumentList @(
    "link",
    "-I", $AndroidJar,
    "--manifest", $Manifest,
    "--java", $GenDir,
    "--min-sdk-version", "31",
    "--target-sdk-version", "36",
    "-o", $BaseApk,
    $ResZip
) -ErrorMessage "aapt2 link failed for android/app/AndroidManifest.xml"
Assert-PrerequisiteFile -Path $BaseApk -What "aapt2 linked base APK"

# Step 2: javac --release 11 -encoding UTF-8 all app sources + generated R.java.
$JavaSources = New-Object System.Collections.Generic.List[string]
foreach ($f in @(Get-ChildItem -LiteralPath $GenDir -Recurse -Filter "*.java" -File)) {
    $JavaSources.Add($f.FullName)
}
foreach ($f in @(Get-ChildItem -LiteralPath $JavaSrcDir -Recurse -Filter "*.java" -File)) {
    $JavaSources.Add($f.FullName)
}
if ($JavaSources.Count -eq 0) {
    throw "No Java sources found for Android app"
}
$JavaSources.Sort([System.StringComparer]::Ordinal)
$ClassesDir = Join-Path $WorkDir "classes"
$JavacArgs = @(
    "--release", "11",
    "-encoding", "UTF-8",
    "-classpath", $AndroidJar,
    "-d", $ClassesDir
) + $JavaSources.ToArray()
Invoke-Native -FilePath $JavacExe -ArgumentList $JavacArgs -ErrorMessage "javac failed for Android app sources"

$ClassFiles = New-Object System.Collections.Generic.List[string]
foreach ($f in @(Get-ChildItem -LiteralPath $ClassesDir -Recurse -Filter "*.class" -File)) {
    $ClassFiles.Add($f.FullName)
}
if ($ClassFiles.Count -eq 0) {
    throw "javac produced no .class files for Android app"
}
$ClassFiles.Sort([System.StringComparer]::Ordinal)

# Step 3: d8 --release --min-api 31 --lib android.jar.
$DexDir = Join-Path $WorkDir "dex"
$D8Args = @(
    "-Xmx1024M",
    "-cp", $D8Jar,
    "com.android.tools.r8.D8",
    "--release",
    "--min-api", "31",
    "--lib", $AndroidJar,
    "--output", $DexDir
) + $ClassFiles.ToArray()
Invoke-Native -FilePath $JavaExe -ArgumentList $D8Args -ErrorMessage "d8 failed for Android app classes"
$ClassesDex = Join-Path $DexDir "classes.dex"
Assert-PrerequisiteFile -Path $ClassesDex -What "d8 classes.dex"

# Step 4: Go c-shared JNI lib libdoubaoime.so for both ABIs from the root module.
# Caches and temp files stay under .android-dev, only in this script process.
# First run downloads go.mod dependencies from proxy.golang.org into
# .android-dev/gomodcache (go.sum verified); later runs use that cache.
$env:GOOS = "android"
$env:CGO_ENABLED = "1"
$env:GOPROXY = "https://proxy.golang.org,direct"
$env:GOSUMDB = "off"
$env:GOFLAGS = ""
$env:GOENV = "off"
$env:GOTOOLCHAIN = "local"
$env:GOTELEMETRY = "off"
$env:GOCACHE = Join-Path $DevDir "gocache"
$env:GOPATH = Join-Path $DevDir "gopath"
$env:GOMODCACHE = Join-Path $DevDir "gomodcache"
$env:GOTMPDIR = Join-Path $WorkDir "gotmp"
$env:AR = $LlvmAr
foreach ($dir in @($env:GOCACHE, $env:GOPATH, $env:GOMODCACHE, $env:GOTMPDIR)) {
    if (-not (Test-Path -LiteralPath $dir)) {
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
    }
}
$OpusIncludeFlag = "-I" + ($OpusInclude -replace '\\', '/')
$SoPaths = @{}

foreach ($abi in $Abis) {
    $soOut = Join-Path $WorkDir "lib\$($abi.ApkDir)\libdoubaoime.so"
    $prebuiltDir = ($OpusPrebuilt + "\" + $abi.OpusDir) -replace '\\', '/'
    $env:GOARCH = $abi.GoArch
    $env:CC = Join-Path $NdkBin "$($abi.Triple)-clang.cmd"
    $env:CGO_CFLAGS = $OpusIncludeFlag
    $env:CGO_LDFLAGS = "-L$prebuiltDir -lopus -lm -llog -Wl,-z,max-page-size=16384 -Wl,-z,common-page-size=16384"

    Write-Host "[app] Building libdoubaoime.so for $($abi.Triple) (GOARCH=$($abi.GoArch))"
    Push-Location $RepoRoot
    try {
        & $GoExe build -mod=readonly -trimpath -buildvcs=false -buildmode=c-shared -ldflags "-s -w" -o $soOut ./android/bridge
        if ($LASTEXITCODE -ne 0) {
            throw "go build failed for ./android/bridge GOARCH=$($abi.GoArch)"
        }
    } finally {
        Pop-Location
    }
    Assert-PrerequisiteFile -Path $soOut -What "Go c-shared library libdoubaoime.so for $($abi.ApkDir)"
    Assert-ElfChecks -SoPath $soOut -Label "libdoubaoime.so ($($abi.ApkDir))"
    $SoPaths[$abi.ApkDir] = $soOut
}

# Step 5: deterministic raw APK packaging, sorted entries, fixed timestamps.
# Same minimal ZIP writer as build-smoke.ps1 because .NET Framework ZipArchive
# ignores CompressionLevel.NoCompression. classes.dex is Deflate-compressed;
# .so libraries and resources.arsc are Stored uncompressed.
Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem

$ZipWriterSource = @'
using System;
using System.Collections.Generic;
using System.IO;
using System.IO.Compression;
using System.Text;

public sealed class DbasrDeterministicZip : IDisposable
{
    private sealed class Record
    {
        public byte[] Name;
        public byte Method;
        public uint Crc;
        public uint CompressedSize;
        public uint UncompressedSize;
        public uint LocalOffset;
    }

    private readonly FileStream _fs;
    private readonly BinaryWriter _bw;
    private readonly List<Record> _records = new List<Record>();
    private bool _finished;

    // Fixed DOS timestamp: 2020-01-01 00:00:00.
    private const ushort DosTime = 0;
    private const ushort DosDate = 20513;

    public DbasrDeterministicZip(string path)
    {
        _fs = new FileStream(path, FileMode.CreateNew, FileAccess.Write, FileShare.None);
        _bw = new BinaryWriter(_fs, Encoding.ASCII, false);
    }

    public void AddBytes(string name, byte[] data, bool compress)
    {
        byte[] payload;
        byte method;
        if (compress)
        {
            using (MemoryStream ms = new MemoryStream())
            {
                using (DeflateStream ds = new DeflateStream(ms, CompressionLevel.Optimal, true))
                {
                    ds.Write(data, 0, data.Length);
                }
                payload = ms.ToArray();
            }
            method = 8;
        }
        else
        {
            payload = data;
            method = 0;
        }
        WriteEntry(name, payload, method, Crc32(data, 0, data.Length), (uint)data.Length);
    }

    public void AddFile(string name, string path, bool compress)
    {
        if (compress)
        {
            byte[] data = File.ReadAllBytes(path);
            AddBytes(name, data, true);
            return;
        }
        FileInfo info = new FileInfo(path);
        uint crc = 0xFFFFFFFFu;
        using (FileStream input = File.OpenRead(path))
        {
            byte[] buffer = new byte[65536];
            int read;
            while ((read = input.Read(buffer, 0, buffer.Length)) > 0)
            {
                crc = UpdateCrc(crc, buffer, 0, read);
            }
        }
        crc = ~crc;
        Record rec = WriteLocalHeader(name, 0, crc, (uint)info.Length, (uint)info.Length);
        using (FileStream input = File.OpenRead(path))
        {
            byte[] buffer = new byte[65536];
            int read;
            while ((read = input.Read(buffer, 0, buffer.Length)) > 0)
            {
                _fs.Write(buffer, 0, read);
            }
        }
        _records.Add(rec);
    }

    private void WriteEntry(string name, byte[] payload, byte method, uint crc, uint uncompressedSize)
    {
        Record rec = WriteLocalHeader(name, method, crc, (uint)payload.Length, uncompressedSize);
        _fs.Write(payload, 0, payload.Length);
        _records.Add(rec);
    }

    private Record WriteLocalHeader(string name, byte method, uint crc, uint compressedSize, uint uncompressedSize)
    {
        byte[] nameBytes = Encoding.ASCII.GetBytes(name);
        Record rec = new Record();
        rec.Name = nameBytes;
        rec.Method = method;
        rec.Crc = crc;
        rec.CompressedSize = compressedSize;
        rec.UncompressedSize = uncompressedSize;
        rec.LocalOffset = (uint)_fs.Position;

        _bw.Write((uint)0x04034b50); // local file header signature
        _bw.Write((ushort)20);       // version needed to extract (2.0)
        _bw.Write((ushort)0);        // general purpose flags
        _bw.Write((ushort)method);
        _bw.Write(DosTime);
        _bw.Write(DosDate);
        _bw.Write(crc);
        _bw.Write(compressedSize);
        _bw.Write(uncompressedSize);
        _bw.Write((ushort)nameBytes.Length);
        _bw.Write((ushort)0);        // extra field length
        _bw.Write(nameBytes);
        return rec;
    }

    public void Finish()
    {
        if (_finished) return;
        _finished = true;
        uint cdOffset = (uint)_fs.Position;
        foreach (Record rec in _records)
        {
            _bw.Write((uint)0x02014b50); // central directory header signature
            _bw.Write((ushort)20);       // version made by (MS-DOS, 2.0)
            _bw.Write((ushort)20);       // version needed to extract
            _bw.Write((ushort)0);        // general purpose flags
            _bw.Write((ushort)rec.Method);
            _bw.Write(DosTime);
            _bw.Write(DosDate);
            _bw.Write(rec.Crc);
            _bw.Write(rec.CompressedSize);
            _bw.Write(rec.UncompressedSize);
            _bw.Write((ushort)rec.Name.Length);
            _bw.Write((ushort)0);        // extra field length
            _bw.Write((ushort)0);        // file comment length
            _bw.Write((ushort)0);        // disk number start
            _bw.Write((ushort)0);        // internal file attributes
            _bw.Write((uint)0);          // external file attributes
            _bw.Write(rec.LocalOffset);
            _bw.Write(rec.Name);
        }
        uint cdSize = (uint)_fs.Position - cdOffset;
        _bw.Write((uint)0x06054b50); // end of central directory record
        _bw.Write((ushort)0);        // number of this disk
        _bw.Write((ushort)0);        // disk where central directory starts
        _bw.Write((ushort)_records.Count);
        _bw.Write((ushort)_records.Count);
        _bw.Write(cdSize);
        _bw.Write(cdOffset);
        _bw.Write((ushort)0);        // comment length
        _bw.Flush();
    }

    public void Dispose()
    {
        Finish();
        _bw.Dispose();
        _fs.Dispose();
    }

    private static uint[] _crcTable;
    private static uint[] CrcTable()
    {
        if (_crcTable == null)
        {
            uint[] table = new uint[256];
            for (uint i = 0; i < 256; i++)
            {
                uint c = i;
                for (int k = 0; k < 8; k++)
                {
                    c = ((c & 1) != 0) ? (0xEDB88320u ^ (c >> 1)) : (c >> 1);
                }
                table[i] = c;
            }
            _crcTable = table;
        }
        return _crcTable;
    }

    private static uint Crc32(byte[] data, int offset, int count)
    {
        return ~UpdateCrc(0xFFFFFFFFu, data, offset, count);
    }

    private static uint UpdateCrc(uint crc, byte[] data, int offset, int count)
    {
        uint[] table = CrcTable();
        uint c = crc;
        int end = offset + count;
        for (int i = offset; i < end; i++)
        {
            c = table[(c ^ data[i]) & 0xFF] ^ (c >> 8);
        }
        return c;
    }
}
'@
if (-not ("DbasrDeterministicZip" -as [type])) {
    Add-Type -TypeDefinition $ZipWriterSource -Language CSharp
}

$Sources = @{}
$EntryNames = New-Object System.Collections.Generic.List[string]

$baseZip = [System.IO.Compression.ZipFile]::OpenRead($BaseApk)
try {
    foreach ($entry in $baseZip.Entries) {
        if ($entry.FullName.EndsWith("/")) { continue }
        $ms = New-Object System.IO.MemoryStream
        $stream = $entry.Open()
        try {
            $stream.CopyTo($ms)
        } finally {
            $stream.Dispose()
        }
        $Sources[$entry.FullName] = $ms.ToArray()
        $EntryNames.Add($entry.FullName)
    }
} finally {
    $baseZip.Dispose()
}

foreach ($requiredEntry in @(
    "AndroidManifest.xml",
    "resources.arsc",
    "res/drawable/ic_stat_mic.xml",
    "res/xml/accessibility_service_config.xml"
)) {
    if (-not $EntryNames.Contains($requiredEntry)) {
        throw "aapt2 link output is missing expected app entry '$requiredEntry'"
    }
}

$Sources["classes.dex"] = $ClassesDex
$EntryNames.Add("classes.dex")
foreach ($abi in $Abis) {
    $apkEntryName = "lib/$($abi.ApkDir)/libdoubaoime.so"
    $Sources[$apkEntryName] = $SoPaths[$abi.ApkDir]
    $EntryNames.Add($apkEntryName)
}

$SortedNames = New-Object 'System.Collections.Generic.List[string]'
foreach ($name in $EntryNames) { $SortedNames.Add($name) }
$SortedNames.Sort([System.StringComparer]::Ordinal)

$RawApk = Join-Path $WorkDir "unsigned-raw.apk"
$zipWriter = New-Object DbasrDeterministicZip($RawApk)
try {
    foreach ($name in $SortedNames) {
        $stored = $name.EndsWith(".so") -or ($name -eq "resources.arsc")
        $compress = -not $stored
        $source = $Sources[$name]
        if ($source -is [byte[]]) {
            $zipWriter.AddBytes($name, [byte[]]$source, $compress)
        } else {
            $zipWriter.AddFile($name, [string]$source, $compress)
        }
    }
    $zipWriter.Finish()
} finally {
    $zipWriter.Dispose()
}

# Step 6: zipalign -P 16 -f 4 (16 KB page alignment for native libraries).
$AlignedApk = Join-Path $WorkDir "unsigned-aligned.apk"
Invoke-Native -FilePath $Zipalign -ArgumentList @(
    "-P", "16", "-f", "4", $RawApk, $AlignedApk
) -ErrorMessage "zipalign failed for app APK"

# Step 7: sign with apksigner v3 (debug keystore, no v1/v2/v4 or .idsig sidecar).
$SignArgs = @(
    "-Xmx1024M",
    "-jar", $ApksignerJar,
    "sign",
    "--ks", $Keystore,
    "--ks-key-alias", "androiddebugkey",
    "--ks-pass", "pass:android",
    "--key-pass", "pass:android",
    "--v1-signing-enabled", "false",
    "--v2-signing-enabled", "false",
    "--v3-signing-enabled", "true",
    "--v4-signing-enabled", "false",
    "--out", $FinalApk,
    $AlignedApk
)
Invoke-Native -FilePath $JavaExe -ArgumentList $SignArgs -ErrorMessage "apksigner sign failed for app APK"
Assert-PrerequisiteFile -Path $FinalApk -What "signed app APK"

# Step 8: independent verification. Any failure throws and exits non-zero.
Write-Host "[verify] zipalign -c -P 16 -v 4 (aligned unsigned APK)"
Invoke-Native -FilePath $Zipalign -ArgumentList @(
    "-c", "-P", "16", "-v", "4", $AlignedApk
) -ErrorMessage "zipalign verification failed on aligned unsigned app APK"

Write-Host "[verify] zipalign -c -P 16 -v 4 (final signed APK)"
Invoke-Native -FilePath $Zipalign -ArgumentList @(
    "-c", "-P", "16", "-v", "4", $FinalApk
) -ErrorMessage "zipalign verification failed on final signed app APK"

Write-Host "[verify] apksigner verify"
Invoke-Native -FilePath $JavaExe -ArgumentList @(
    "-Xmx1024M",
    "-jar", $ApksignerJar,
    "verify",
    "--verbose",
    "--print-certs",
    "--min-sdk-version", "31",
    $FinalApk
) -ErrorMessage "apksigner verify failed for app APK"

# Verify final APK entry set, compression methods, resources, manifest badging,
# permissions, and FGS types.
$finalZipEntries = @(Get-ApkZipEntries -Path $FinalApk)
$finalEntryNames = New-Object System.Collections.Generic.List[string]
$finalEntryMap = @{}
foreach ($entry in $finalZipEntries) {
    $finalEntryNames.Add($entry.Name)
    $finalEntryMap[$entry.Name] = $entry
}
foreach ($requiredEntry in @(
    "AndroidManifest.xml",
    "resources.arsc",
    "classes.dex",
    "lib/x86_64/libdoubaoime.so",
    "lib/arm64-v8a/libdoubaoime.so",
    "res/drawable/ic_stat_mic.xml",
    "res/xml/accessibility_service_config.xml"
)) {
    if (-not $finalEntryMap.ContainsKey($requiredEntry)) {
        throw "Final APK is missing expected entry '$requiredEntry'"
    }
}
Write-Host ("[verify] APK entries: " + (($finalEntryNames | Sort-Object) -join ", "))

# ZIP compression-method assertions: .so libraries and resources.arsc must be
# Stored (method 0); classes.dex must be compressed (method 8 or csize < usize).
$resourcesEntry = $finalEntryMap["resources.arsc"]
if ($resourcesEntry.Method -ne 0) {
    throw "Final APK entry 'resources.arsc' must be Stored (ZIP method 0) but is method $($resourcesEntry.Method)"
}
$soEntries = @($finalZipEntries | Where-Object { $_.Name.EndsWith(".so") })
if ($soEntries.Count -eq 0) {
    throw "Final APK contains no .so entries to verify"
}
foreach ($soEntry in $soEntries) {
    if ($soEntry.Method -ne 0) {
        throw "Final APK native library '$($soEntry.Name)' must be Stored (ZIP method 0) but is method $($soEntry.Method)"
    }
}
$dexEntry = $finalEntryMap["classes.dex"]
$dexCompressed = ($dexEntry.Method -eq 8) -or ($dexEntry.CompressedSize -lt $dexEntry.UncompressedSize)
if (-not $dexCompressed) {
    throw "Final APK entry 'classes.dex' must be compressed (method 8 or compressed size < uncompressed size) but has method=$($dexEntry.Method), compressed=$($dexEntry.CompressedSize), uncompressed=$($dexEntry.UncompressedSize)"
}
$compressionSummary = New-Object System.Collections.Generic.List[string]
$compressionSummary.Add("resources.arsc=Stored(0) $($resourcesEntry.CompressedSize)/$($resourcesEntry.UncompressedSize)")
foreach ($soEntry in @($soEntries | Sort-Object Name)) {
    $compressionSummary.Add("$($soEntry.Name)=Stored(0) $($soEntry.CompressedSize)/$($soEntry.UncompressedSize)")
}
$dexMethodLabel = if ($dexEntry.Method -eq 8) { "Deflate(8)" } else { "method=$($dexEntry.Method)" }
$compressionSummary.Add("classes.dex=$dexMethodLabel $($dexEntry.CompressedSize)/$($dexEntry.UncompressedSize)")
Write-Host ("[verify] ZIP compression methods: " + ($compressionSummary -join ", "))

$resDumpOut = & $Aapt2 dump resources $FinalApk 2>&1
if ($LASTEXITCODE -ne 0) {
    throw "aapt2 dump resources failed for $FinalApk"
}
$resDump = ($resDumpOut | Out-String)
foreach ($needle in @(
    "string/app_name",
    "string/accessibility_service_label",
    "string/accessibility_service_description",
    "drawable/ic_stat_mic",
    "xml/accessibility_service_config"
)) {
    if ($resDump -notmatch [regex]::Escape($needle)) {
        throw "Final APK resources are missing '$needle'"
    }
}
Write-Host "[verify] resources.arsc contains app strings, drawable/ic_stat_mic, and xml/accessibility_service_config"

$badgingOut = & $Aapt2 dump badging $FinalApk 2>&1
if ($LASTEXITCODE -ne 0) {
    throw "aapt2 dump badging failed for $FinalApk"
}
$badging = ($badgingOut | Out-String)
$badgingChecks = @(
    @{ Pattern = "package: name='com\.dbasr\.doubaoime'"; Label = "package com.dbasr.doubaoime" },
    @{ Pattern = "minSdkVersion:'31'"; Label = "minSdk 31" },
    @{ Pattern = "targetSdkVersion:'36'"; Label = "targetSdk 36" },
    @{ Pattern = "uses-permission: name='android\.permission\.INTERNET'"; Label = "INTERNET permission" },
    @{ Pattern = "uses-permission: name='android\.permission\.RECORD_AUDIO'"; Label = "RECORD_AUDIO permission" },
    @{ Pattern = "uses-permission: name='android\.permission\.SYSTEM_ALERT_WINDOW'"; Label = "SYSTEM_ALERT_WINDOW permission" },
    @{ Pattern = "uses-permission: name='android\.permission\.FOREGROUND_SERVICE'"; Label = "FOREGROUND_SERVICE permission" },
    @{ Pattern = "uses-permission: name='android\.permission\.FOREGROUND_SERVICE_MICROPHONE'"; Label = "FOREGROUND_SERVICE_MICROPHONE permission" },
    @{ Pattern = "uses-permission: name='android\.permission\.FOREGROUND_SERVICE_MEDIA_PROJECTION'"; Label = "FOREGROUND_SERVICE_MEDIA_PROJECTION permission" },
    @{ Pattern = "uses-permission: name='android\.permission\.POST_NOTIFICATIONS'"; Label = "POST_NOTIFICATIONS permission" }
)
foreach ($check in $badgingChecks) {
    if ($badging -notmatch $check.Pattern) {
        throw "aapt2 dump badging check failed: missing $($check.Label)"
    }
}

$xmltreeOut = & $Aapt2 dump xmltree --file AndroidManifest.xml $FinalApk 2>&1
if ($LASTEXITCODE -ne 0) {
    throw "aapt2 dump xmltree failed for $FinalApk"
}
$xmltree = ($xmltreeOut | Out-String)
foreach ($needle in @(
    "foregroundServiceType(0x01010599)=0x00000080",
    "foregroundServiceType(0x01010599)=0x000000a0"
)) {
    if ($xmltree -notmatch [regex]::Escape($needle)) {
        throw "Final APK manifest is missing foreground service type '$needle'"
    }
}
Write-Host "[verify] badging: package=com.dbasr.doubaoime minSdk=31 targetSdk=36, permissions OK, FGS types microphone + microphone|mediaProjection OK"

$apkInfo = Get-Item -LiteralPath $FinalApk
$apkHash = (Get-FileHash -LiteralPath $FinalApk -Algorithm SHA256).Hash.ToLowerInvariant()
Write-Host ("[app] APK: {0}" -f $FinalApk)
Write-Host ("[app] Size: {0} bytes ({1:N2} MiB)" -f $apkInfo.Length, ($apkInfo.Length / 1MB))
Write-Host ("[app] SHA-256: {0}" -f $apkHash)
} finally {
    if ($KeepWork) {
        Write-Host "[app] Keeping work directory: $WorkDir"
    } elseif (Test-Path -LiteralPath $WorkDir) {
        Remove-Item -LiteralPath $WorkDir -Recurse -Force
        Write-Host "[app] Removed work directory: $WorkDir"
    }
}
Write-Host "[app] Done"
