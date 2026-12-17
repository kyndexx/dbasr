# Local Android Toolchain and Phase 1 Smoke Fixture

This directory makes the minimal Android toolchain and the Phase 1 JNI/Opus smoke
APK reproducible without installing an Android SDK/NDK system-wide. Everything
downloaded or generated stays under the gitignored `.android-dev/` directory at
the repository root. The scripts never write to system directories, PATH,
registry, or persistent environment variables.

## Host prerequisites (existing host tools)

The scripts reuse these tools already present on the development host; they are
not bundled or installed by the scripts:

- **Windows 10/11 x64** and **PowerShell 5.1+** (Windows PowerShell or `pwsh`).
- **Internet access during bootstrap** plus `curl.exe` and `tar.exe` (both ship
  with Windows 10 1803+ and Git for Windows).
- **Go 1.26.4** (`>= 1.24`) on `PATH` for `build-smoke.ps1`. Tested with
  `go1.26.4 windows/amd64`.
- **JDK 21** (`java.exe`, `javac.exe`, `keytool.exe`). Tested with Temurin/Oracle
  JDK `21.0.3`. The scripts discover it through `JAVA_HOME`, `PATH`, or standard
  install roots such as `C:\Program Files\Java\jdk-21` (no environment changes).
- **CMake** on `PATH` for the bootstrap libopus build. Tested with CMake
  `4.4.1` (needs `>= 3.16`).
- **MinGW make** (`mingw32-make.exe`) on `PATH` for the bootstrap libopus build.
  Tested with `D:\Program Files\mingw64\bin\mingw32-make.exe`.
- **MuMu adb (optional, only for manual emulator smoke testing)**:
  `C:\Program Files\Netease\MuMu\nx_main\adb.exe` targeting MuMu instance
  `127.0.0.1:16384` (API 32 emulator used during development).

## Usage (from the repository root)

```powershell
# 1. Bootstrap the trimmed local toolchain into .android-dev/ (idempotent)
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/android/bootstrap.ps1

# 2. Build, package, sign, and verify the tracked smoke APK
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/android/build-smoke.ps1
```

The same commands work from Git Bash. Both scripts use `.android-dev/` by
default. For an isolated clean-bootstrap test, pass `-DevDir`; `build-smoke.ps1`
also accepts `-KeepWork` to retain intermediate files under
`.android-dev/out/smoke/work/`:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/android/bootstrap.ps1 -DevDir C:\Temp\android-dev-clean
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/android/build-smoke.ps1 -DevDir C:\Temp\android-dev-clean
```

Missing host prerequisites fail with a clear message before downloads begin
(for example, a missing `go.exe` reports that Go 1.26.4 is required and that the
script does not modify PATH).

## What `bootstrap.ps1` does

Pinned upstream artifacts:

| Component | Pinned URL |
| --- | --- |
| SDK platform 36 r02 | `https://dl.google.com/android/repository/platform-36_r02.zip` |
| Build-tools 36.0.0 | `https://dl.google.com/android/repository/build-tools_r36_windows.zip` |
| NDK r28c (Windows) | `https://dl.google.com/android/repository/android-ndk-r28c-windows.zip` |
| libopus 1.5.2 source | `https://downloads.xiph.org/releases/opus/opus-1.5.2.tar.gz` |

Each component is validated first and skipped when already complete inside
`.android-dev/`, so rerunning the script does not re-download or rebuild
unnecessarily. Missing components are downloaded to `.android-dev/tmp/` and
selectively extracted; downloaded archives and `tmp/` are deleted in `finally`
blocks, including on errors.

Extracted layout under `.android-dev/`:

- `sdk/platforms/android-36/` - `android.jar`, `build.prop`, `framework.aidl`,
  `sdk.properties`, `source.properties`.
- `sdk/build-tools/36.0.0/` - `aapt2.exe`, `zipalign.exe`, `lib/d8.jar`,
  `lib/apksigner.jar`, `d8.bat`, `apksigner.bat`, `libLLVM_android.dll`,
  `libclang_android.dll`, `libwinpthread-1.dll`, metadata and `NOTICE.txt`.
- `ndk/toolchains/llvm/prebuilt/windows-x86_64/` - trimmed NDK r28c:
  `clang.exe`, `ld.lld.exe`, `libxml2.dll`, `libwinpthread-1.dll`,
  `llvm-ar/ranlib/nm/objcopy/strip/readelf.exe`, the API 31
  `x86_64-`/`aarch64-linux-android31-clang{,.cmd}` wrappers, clang 19 headers,
  builtins + `libunwind.a` for both ABIs, full `sysroot/usr/include/` (including
  `jni.h`), and API 31 sysroot libs for `x86_64-linux-android` and
  `aarch64-linux-android`. The full ~2 GB NDK is never extracted.
- `libopus/` - libopus 1.5.2 source plus
  `libopus/prebuilt/{x86_64,arm64}/libopus.a`.
- `toolchains-android-clang.cmake` - copied from
  `scripts/android/cmake-toolchain.cmake`.

Static `libopus.a` is built for `x86_64` and `arm64` with CMake + MinGW make via
the local clang toolchain, with `-fPIC`/`CMAKE_POSITION_INDEPENDENT_CODE=ON`
(asserted in `CMakeCache.txt`). The archive is copied to
`libopus/prebuilt/<abi>/libopus.a`, and `libopus/build-<abi>/` is deleted after
copying. (The `lrint`/`lrintf` `-W#warning` messages from libopus are expected
for cross-compilation because CMake cannot run target binaries; opus falls back
to a standard cast.)

`keystore/debug.keystore` is generated once with the existing JDK `keytool`
(alias `androiddebugkey`, store/key password `android`, PKCS12) if absent.
`gopath/`, `gomodcache/`, and `gocache/` are created locally under `.android-dev/`.

Final validation runs the NDK wrappers for both ABIs on a small probe that
includes `<jni.h>` and links a shared object against the trimmed sysroot, and
checks that each prebuilt `libopus.a` defines `opus_encode` and
`opus_get_version_string`.

## Smoke fixture (`scripts/android/smoke/`)

Tracked fixture files:

- `smoke/bridge/` - Go `c-shared` package (`bridge.go`, `jni.c`, `go.mod`) using
  cgo to call `opus_encoder_create`, `opus_encode`, and
  `opus_encoder_destroy`; `jni.c` provides
  `Java_com_dbasr_hellojni_MainActivity_nativeHello` and frees the returned C
  string via `GoFreeCString`.
- `smoke/src/com/dbasr/hellojni/MainActivity.java` - loads `libgojni`, calls the
  native method, logs the result under tag `DbasrSmoke` (expected:
  `libopus 1.5.2 encoded=... hex=...`), and displays it.
- `smoke/AndroidManifest.xml` - package `com.dbasr.hellojni`, `minSdk 31`,
  `targetSdk 36`, `android:extractNativeLibs="false"`,
  `android:allowBackup="false"`.
- `smoke/res/values/strings.xml` - minimal resource for `aapt2 compile`.

## What `build-smoke.ps1` does

The raw no-Gradle pipeline is:

1. `aapt2 compile --dir scripts/android/smoke/res -o work/res.zip`
2. `aapt2 link` against `android-36/android.jar` with minSdk 31 / targetSdk 36,
   generating `R.java` into `work/gen/`
3. `javac --release 11 -encoding UTF-8 -classpath android.jar`
4. `d8 --release --min-api 31 --lib android.jar` via
   `java -cp lib/d8.jar com.android.tools.r8.D8`
5. Build `libgojni.so` for `GOARCH=amd64` (`x86_64`) and `GOARCH=arm64`
   (`arm64-v8a`) with Go 1.26.4, `CGO_ENABLED=1`, `GOOS=android`, the NDK API 31
   clang `.cmd` wrapper, `-buildmode=c-shared`, static per-ABI `libopus.a`
   (`-lopus -lm -llog`), and
   `-Wl,-z,max-page-size=16384 -Wl,-z,common-page-size=16384`. Cache variables
   (`GOCACHE`, `GOPATH`, `GOMODCACHE`, `GOTMPDIR`) are set only in the script
   process and point inside `.android-dev/`.
6. Repack entries in ordinal-sorted order with fixed DOS timestamps
   (`2020-01-01 00:00:00`): `classes.dex` Deflate-compressed, `.so` libraries
   and `resources.arsc` Stored uncompressed.
7. `zipalign -P 16 -f 4` (16 KB alignment for native libraries).
8. `apksigner sign` with the local debug keystore using APK Signature Scheme v3
   only (v1/v2/v4 disabled, no `.idsig` sidecar).
9. Verify and fail non-zero on any error:
   - `zipalign -c -P 16 -v 4` on the aligned unsigned and final signed APKs
   - `apksigner verify --verbose --print-certs --min-sdk-version 31`
   - `llvm-readelf -l` on both ABI libraries: every `PT_LOAD` must have
     `p_align=0x4000`, no `DT_TEXTREL`, and no `libopus.so` `DT_NEEDED`
     (libopus is statically linked).

Final output is `.android-dev/out/smoke/smoke.apk`. Intermediate
`out/smoke/work/` (gen/classes/dex/unsigned APKs/so) is removed after success
unless `-KeepWork` is passed.

### Determinism notes

- Within one `.android-dev/` (same keystore, same pinned SDK/NDK/libopus/Go/JDK),
  two consecutive `build-smoke.ps1` runs produced an identical APK SHA-256
  (`6c7afd21ab1efd4af7f386f61dc0a7a065efcc727db85998626a463f8dbecda1`,
  `4,383,063` bytes) on this host. Entry order, timestamps, compression methods,
  and alignment are pinned by the script.
- A clean bootstrap into a different directory generates a new debug keypair and
  certificate (different random key and validity timestamps), so the signed APK
  is **not** expected to be byte-identical across fresh bootstraps or hosts; in
  the clean-bootstrap test the APK had the same structure/size class but a
  different SHA-256 (`905902cc...`, 4,387,159 bytes). Toolchain and host
  versions (JDK, .NET DeflateStream, zipalign, apksigner, Go) can also affect
  bytes if changed. Do not claim cross-host/clean-bootstrap byte-for-byte
  reproducibility.

## Optional MuMu emulator E2E check

```powershell
$adb = "C:\Program Files\Netease\MuMu\nx_main\adb.exe"
$dev = "127.0.0.1:16384"
& $adb -s $dev install -r .android-dev\out\smoke\smoke.apk
& $adb -s $dev logcat -c
& $adb -s $dev shell am start -W -n com.dbasr.hellojni/.MainActivity
& $adb -s $dev logcat -d -v brief -s DbasrSmoke:I
& $adb -s $dev uninstall com.dbasr.hellojni
```

Expected logcat line:

```text
I/DbasrSmoke(...): libopus 1.5.2 encoded=17 hex=4805d3f26b0ae5c9e6b9a2e60435c6af38
```

On the API 32 MuMu emulator the app runs the `x86_64` library. The `arm64-v8a`
library is ELF-verified (16 KB `PT_LOAD` alignment, static libopus) by the build
script, but its runtime execution is only verified on an arm64 device/emulator
when one is available. Uninstall the test APK after checking; the scripts do not
touch user registry keys or real app preferences.

## Real Android app (`build-app.ps1`)

The real app sources live outside this directory:

- Java/Android app: `android/app/AndroidManifest.xml`, `android/app/res/**`,
  `android/app/src/**` (package `com.dbasr.doubaoime`; `NativeBridge` loads
  `libdoubaoime.so`).
- Go JNI bridge: `android/bridge/**`, built from the repository root module as
  package `./android/bridge`. `build-app.ps1` requires `android/bridge` to be
  present and compilable; it fails clearly if the bridge/app files are missing
  or any compile/link step fails.

Usage (after `bootstrap.ps1`, from the repository root):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/android/build-app.ps1
```

Optional parameters: `-DevDir <path>` (default `.android-dev`) and `-KeepWork`
(keep `out/app/work/` for inspection). The script never touches
`.android-dev/tmp` and does not modify existing smoke output.

The no-Gradle pipeline mirrors `build-smoke.ps1` and additionally packages the
real app resources/classes:

1. `aapt2 compile --dir android/app/res` and `aapt2 link` against
   `android/app/AndroidManifest.xml`, `android-36/android.jar`, minSdk 31 /
   targetSdk 36, generating `R.java`.
2. `javac --release 11 -encoding UTF-8` over all `android/app/src/**/*.java`
   plus generated `R.java`.
3. `d8 --release --min-api 31 --lib android.jar`.
4. Builds `libdoubaoime.so` from `./android/bridge` for both
   `GOARCH=amd64` (`x86_64`) and `GOARCH=arm64` (`arm64-v8a`) with
   `CGO_ENABLED=1`, NDK API 31 clang `.cmd` wrappers, `AR=llvm-ar`,
   `CGO_CFLAGS=-I<dev>/libopus/include`,
   `CGO_LDFLAGS=-L<dev>/libopus/prebuilt/<abi> -lopus -lm -llog -Wl,-z,max-page-size=16384 -Wl,-z,common-page-size=16384`,
   `-buildmode=c-shared -ldflags "-s -w"`.
   `GOCACHE`/`GOPATH`/`GOMODCACHE`/`GOTMPDIR` stay under `.android-dev/` for the
   script process only. The first app build downloads `go.mod` dependencies
   (for example `github.com/gorilla/websocket`) into `.android-dev/gomodcache`
   with `go.sum` verification; later builds reuse that local cache.
5. Deterministically repacks sorted entries with fixed DOS timestamp
   `2020-01-01 00:00:00`: `classes.dex` compressed, `.so` libraries and
   `resources.arsc` Stored uncompressed, all manifest/resource XML entries
   included; `zipalign -P 16 -f 4`; `apksigner` v3-only debug signing with
   `.android-dev/keystore/debug.keystore`.
6. Verifies and fails non-zero on any error:
   - `zipalign -c -P 16 -v 4` on aligned unsigned and final APKs
   - `apksigner verify --verbose --print-certs --min-sdk-version 31`
   - `llvm-readelf -l` on both ABI `libdoubaoime.so` files: every `PT_LOAD`
     `p_align=0x4000`, no `DT_TEXTREL`, no `DT_NEEDED` for `libopus.so`
   - final APK contains `AndroidManifest.xml`, `resources.arsc`, `classes.dex`,
     both `lib/<abi>/libdoubaoime.so` entries,
     `res/drawable/ic_stat_mic.xml`, and
     `res/xml/accessibility_service_config.xml`
   - final signed APK ZIP compression methods: `.so` libraries and
     `resources.arsc` are Stored (method 0); `classes.dex` is compressed
     (method 8 or compressed size smaller than uncompressed size)
   - `aapt2 dump resources` contains the app strings, drawable, and
     accessibility XML resource
   - `aapt2 dump badging`/`dump xmltree` checks package
     `com.dbasr.doubaoime`, minSdk 31, targetSdk 36, required permissions
     (`INTERNET`, `RECORD_AUDIO`, `SYSTEM_ALERT_WINDOW`,
     `FOREGROUND_SERVICE`, `FOREGROUND_SERVICE_MICROPHONE`,
     `FOREGROUND_SERVICE_MEDIA_PROJECTION`, `POST_NOTIFICATIONS`), and FGS
     types for `DictationService` (microphone) and `SubtitleService`
     (microphone|mediaProjection).

Final output: `.android-dev/out/app/doubaoime-android.apk`. The work directory
`.android-dev/out/app/work/` is removed in a `finally` block after success or
failure unless `-KeepWork` is passed. The script prints the final APK path, byte
size, and SHA-256.

### Unverified risks / verification scope (Android app)

`build-app.ps1` verifies build inputs, packaging, v3 signing, 16 KB ELF
alignment, static libopus linkage, ZIP compression methods, resources, and
manifest badging/permissions/FGS types. It does not run the app and does not
claim runtime coverage for:

- API 33+ `POST_NOTIFICATIONS` runtime permission flow.
- API 34+ foreground-service/mediaProjection ordering and MediaProjection
  consent/auto-stop interactions.
- API 35+/Android 16 behavior: lock auto-stop, edge-to-edge layouts, and
  predictive-back handling.
- Actual `arm64-v8a` runtime execution (the current MuMu emulator is x86_64 and
  runs the `x86_64` library).
- Cross-app Accessibility insertion edge cases: password/non-editable fields,
  focus/window mismatch fallback, and clipboard+Toast fallback with a real ASR
  result.
- Long-text overlay tail runtime behavior and truncation.

Leader E2E on MuMu API 32 covered registration/ready state, overlays, dictation
start/finish, microphone/system subtitle capture, notification stop, and
accessibility enablement. These scripts do not claim the unverified items above.
