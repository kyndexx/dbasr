param(
    [string]$DevDir = "",
    [switch]$KeepWork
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

$SmokeDir = Join-Path $ScriptDir "smoke"
$Manifest = Join-Path $SmokeDir "AndroidManifest.xml"
$ResDir = Join-Path $SmokeDir "res"
$JavaSrcDir = Join-Path $SmokeDir "src"
$BridgeDir = Join-Path $SmokeDir "bridge"

$AndroidJar = Join-Path $DevDir "sdk\platforms\android-36\android.jar"
$BuildToolsDir = Join-Path $DevDir "sdk\build-tools\36.0.0"
$Aapt2 = Join-Path $BuildToolsDir "aapt2.exe"
$Zipalign = Join-Path $BuildToolsDir "zipalign.exe"
$D8Jar = Join-Path $BuildToolsDir "lib\d8.jar"
$ApksignerJar = Join-Path $BuildToolsDir "lib\apksigner.jar"

$NdkBin = Join-Path $DevDir "ndk\toolchains\llvm\prebuilt\windows-x86_64\bin"
$Readelf = Join-Path $NdkBin "llvm-readelf.exe"
$OpusInclude = Join-Path $DevDir "libopus\include"
$OpusPrebuilt = Join-Path $DevDir "libopus\prebuilt"
$Keystore = Join-Path $DevDir "keystore\debug.keystore"
$OutDir = Join-Path $DevDir "out\smoke"
$WorkDir = Join-Path $OutDir "work"
$FinalApk = Join-Path $OutDir "smoke.apk"

$Abis = @(
    @{ Name = "x86_64"; ApkDir = "x86_64"; GoArch = "amd64"; Triple = "x86_64-linux-android31" },
    @{ Name = "arm64"; ApkDir = "arm64-v8a"; GoArch = "arm64"; Triple = "aarch64-linux-android31" }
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

function Assert-ElfChecks {
    param([string]$SoPath, [string]$Label)

    $out = & $Readelf -l $SoPath 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "llvm-readelf -l failed for $SoPath"
    }
    $loadCount = 0
    $aligns = @()
    foreach ($line in @($out)) {
        $text = [string]$line
        if ($text -match '^\s*LOAD\s+') {
            $parts = @($text.Trim() -split '\s+')
            $align = $parts[$parts.Length - 1].ToLowerInvariant()
            $aligns += $align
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
Write-Host "[smoke] Go: $goVersionLine"

$JavacExe = Resolve-JdkTool -ToolName "javac.exe"
$JavaExe = Resolve-JdkTool -ToolName "java.exe"

# Local toolchain validation (never downloads; bootstrap.ps1 owns downloads).
if (-not (Test-Path -LiteralPath $DevDir -PathType Container)) {
    throw "Local toolchain directory not found: $DevDir. Run scripts/android/bootstrap.ps1 first."
}
Assert-PrerequisiteFile -Path $AndroidJar -What "Android platform 36 android.jar"
Assert-PrerequisiteFile -Path $Aapt2 -What "build-tools aapt2.exe"
Assert-PrerequisiteFile -Path $Zipalign -What "build-tools zipalign.exe"
Assert-PrerequisiteFile -Path $D8Jar -What "build-tools lib/d8.jar"
Assert-PrerequisiteFile -Path $ApksignerJar -What "build-tools lib/apksigner.jar"
Assert-PrerequisiteFile -Path $Readelf -What "NDK llvm-readelf.exe"
Assert-PrerequisiteFile -Path (Join-Path $OpusInclude "opus.h") -What "libopus include/opus.h"
foreach ($abi in $Abis) {
    Assert-PrerequisiteFile -Path (Join-Path $NdkBin "$($abi.Triple)-clang.cmd") -What "NDK clang wrapper $($abi.Triple)-clang.cmd"
    Assert-PrerequisiteFile -Path (Join-Path $OpusPrebuilt "$($abi.Name)\libopus.a") -What "static libopus.a for $($abi.Name)"
}
Assert-PrerequisiteFile -Path $Manifest -What "smoke AndroidManifest.xml"
Assert-PrerequisiteDir -Path $ResDir -What "smoke res"
Assert-PrerequisiteDir -Path $JavaSrcDir -What "smoke Java source"
Assert-PrerequisiteDir -Path $BridgeDir -What "smoke Go bridge"

Write-Host "[smoke] Toolchain root: $DevDir"
Initialize-DebugKeystore -KeystorePath $Keystore

if (-not (Test-Path -LiteralPath $OutDir)) {
    New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
}
if (Test-Path -LiteralPath $WorkDir) {
    Remove-Item -LiteralPath $WorkDir -Recurse -Force
}
if (Test-Path -LiteralPath $FinalApk) {
    Remove-Item -LiteralPath $FinalApk -Force
}
foreach ($sub in @("res", "gen", "classes", "dex", "go\x86_64", "go\arm64", "gotmp")) {
    New-Item -ItemType Directory -Force -Path (Join-Path $WorkDir $sub) | Out-Null
}

# Step 1: aapt2 compile + link.
$ResZip = Join-Path $WorkDir "res.zip"
Invoke-Native -FilePath $Aapt2 -ArgumentList @(
    "compile", "--dir", $ResDir, "-o", $ResZip
) -ErrorMessage "aapt2 compile failed"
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
) -ErrorMessage "aapt2 link failed"
Assert-PrerequisiteFile -Path $BaseApk -What "aapt2 linked base APK"

# Step 2: javac --release 11 against android.jar and generated R.java.
$JavaSources = New-Object System.Collections.Generic.List[string]
foreach ($f in @(Get-ChildItem -LiteralPath $GenDir -Recurse -Filter "*.java")) {
    $JavaSources.Add($f.FullName)
}
foreach ($f in @(Get-ChildItem -LiteralPath $JavaSrcDir -Recurse -Filter "*.java")) {
    $JavaSources.Add($f.FullName)
}
if ($JavaSources.Count -eq 0) {
    throw "No Java sources found for smoke fixture"
}
$ClassesDir = Join-Path $WorkDir "classes"
$JavacArgs = @(
    "--release", "11",
    "-encoding", "UTF-8",
    "-classpath", $AndroidJar,
    "-d", $ClassesDir
) + $JavaSources.ToArray()
Invoke-Native -FilePath $JavacExe -ArgumentList $JavacArgs -ErrorMessage "javac failed"

$ClassFiles = @(Get-ChildItem -LiteralPath $ClassesDir -Recurse -Filter "*.class" | ForEach-Object { $_.FullName })
if ($ClassFiles.Count -eq 0) {
    throw "javac produced no .class files"
}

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
) + $ClassFiles
Invoke-Native -FilePath $JavaExe -ArgumentList $D8Args -ErrorMessage "d8 failed"
$ClassesDex = Join-Path $DexDir "classes.dex"
Assert-PrerequisiteFile -Path $ClassesDex -What "d8 classes.dex"

# Step 4: Go c-shared JNI bridge with static libopus per ABI.
# All caches and temp files stay inside .android-dev, and only for this script process.
$env:GOOS = "android"
$env:CGO_ENABLED = "1"
$env:GOPROXY = "off"
$env:GOSUMDB = "off"
$env:GOFLAGS = ""
$env:GOENV = "off"
$env:GOTOOLCHAIN = "local"
$env:GOTELEMETRY = "off"
$env:GOCACHE = Join-Path $DevDir "gocache"
$env:GOPATH = Join-Path $DevDir "gopath"
$env:GOMODCACHE = Join-Path $DevDir "gomodcache"
$env:GOTMPDIR = Join-Path $WorkDir "gotmp"
foreach ($dir in @($env:GOCACHE, $env:GOPATH, $env:GOMODCACHE, $env:GOTMPDIR)) {
    if (-not (Test-Path -LiteralPath $dir)) {
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
    }
}
$OpusIncludeFlag = "-I" + ($OpusInclude -replace '\\', '/')

$SoPaths = @{}
foreach ($abi in $Abis) {
    $soOut = Join-Path $WorkDir "go\$($abi.Name)\libgojni.so"
    $prebuiltDir = ($OpusPrebuilt + "\" + $abi.Name) -replace '\\', '/'
    $env:GOARCH = $abi.GoArch
    $env:CC = Join-Path $NdkBin "$($abi.Triple)-clang.cmd"
    $env:CGO_CFLAGS = $OpusIncludeFlag
    $env:CGO_LDFLAGS = "-L$prebuiltDir -Wl,-z,max-page-size=16384 -Wl,-z,common-page-size=16384"

    Write-Host "[smoke] Building libgojni.so for $($abi.Triple) (GOARCH=$($abi.GoArch))"
    Push-Location $BridgeDir
    try {
        & $GoExe build -trimpath -buildmode=c-shared -ldflags "-s -w" -o $soOut .
        if ($LASTEXITCODE -ne 0) {
            throw "go build failed for GOARCH=$($abi.GoArch)"
        }
    } finally {
        Pop-Location
    }
    Assert-PrerequisiteFile -Path $soOut -What "Go c-shared library for $($abi.Name)"
    Assert-ElfChecks -SoPath $soOut -Label "libgojni.so ($($abi.Name))"
    $SoPaths[$abi.Name] = $soOut
}

# Step 5: deterministic raw APK packaging, sorted entries, fixed timestamps.
# A tiny ZIP writer is used because .NET Framework's ZipArchive ignores
# CompressionLevel.NoCompression; it also pins DOS timestamps and entry order.
# classes.dex is Deflate-compressed; .so and resources.arsc are Stored uncompressed.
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

$Sources["classes.dex"] = $ClassesDex
$EntryNames.Add("classes.dex")
foreach ($abi in $Abis) {
    $apkEntryName = "lib/$($abi.ApkDir)/libgojni.so"
    $Sources[$apkEntryName] = $SoPaths[$abi.Name]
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
) -ErrorMessage "zipalign failed"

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
Invoke-Native -FilePath $JavaExe -ArgumentList $SignArgs -ErrorMessage "apksigner sign failed"
Assert-PrerequisiteFile -Path $FinalApk -What "signed smoke APK"

# Step 8: independent verification. Any failure throws and exits non-zero.
Write-Host "[verify] zipalign -c -P 16 -v 4 (aligned unsigned APK)"
Invoke-Native -FilePath $Zipalign -ArgumentList @(
    "-c", "-P", "16", "-v", "4", $AlignedApk
) -ErrorMessage "zipalign verification failed on aligned unsigned APK"

Write-Host "[verify] zipalign -c -P 16 -v 4 (final signed APK)"
Invoke-Native -FilePath $Zipalign -ArgumentList @(
    "-c", "-P", "16", "-v", "4", $FinalApk
) -ErrorMessage "zipalign verification failed on final signed APK"

Write-Host "[verify] apksigner verify"
Invoke-Native -FilePath $JavaExe -ArgumentList @(
    "-Xmx1024M",
    "-jar", $ApksignerJar,
    "verify",
    "--verbose",
    "--print-certs",
    "--min-sdk-version", "31",
    $FinalApk
) -ErrorMessage "apksigner verify failed"

$apkInfo = Get-Item -LiteralPath $FinalApk
$apkHash = (Get-FileHash -LiteralPath $FinalApk -Algorithm SHA256).Hash.ToLowerInvariant()
Write-Host ("[smoke] APK: {0}" -f $FinalApk)
Write-Host ("[smoke] Size: {0} bytes ({1:N2} MiB)" -f $apkInfo.Length, ($apkInfo.Length / 1MB))
Write-Host ("[smoke] SHA-256: {0}" -f $apkHash)

if (-not $KeepWork) {
    Remove-Item -LiteralPath $WorkDir -Recurse -Force
}
Write-Host "[smoke] Done"
