# Architecture

This repository is organized for **Windows + Android** dual-platform
development while keeping the current Windows tray application behavior and
single-exe packaging intact.

## Layers

```
+-----------------------------------------------------------------------+
| Entry points                                                          |
|  cmd/tray (Windows GUI, //go:build windows)                           |
|  cmd/{asr_client,decode_frames,pcm_test,register} (portable dev)      |
|  cmd/{mictest,transcribe} (Windows dev tools, //go:build windows)     |
+-----------------------------------------------------------------------+
| Platform: Windows only (internal/platform/windows/*, //go:build       |
| windows)                                                              |
|  mic/      Win32 waveIn + WASAPI system/process loopback, devices     |
|  opusenc/  embedded opus.dll + pure-Go in-memory PE loader            |
|  opus/     OpusEncoder (slab-owned PCM->Opus frames) adapter          |
|  store/    registry persistence (HKCU\Software\DoubaoIME), autostart  |
|  tray/    Win32 UI: overlay, subtitle, floating ball, toast, settings |
+-----------------------------------------------------------------------+
| Portable core (internal/core/*, pure Go, no Windows/CGO)              |
|  audio/    WAVEFORMATEX parsing, downmix, resampler, frame encode,    |
|            FrameEncoder interface boundary used by orchestration      |
|  config/   SubtitleConfig / FloatingBallConfig / SubtitleAudioConfig, |
|            defaults, normalization, parsing, line-migration rules     |
|  subtitle/ sentence segmentation/formatting, merge/provisional tail,  |
|            Chinese translation scheduler/cache/retry, soft wrap,      |
|            rotation / stream-chunk policies, silence tracker          |
|  delivery/ dictation delivery decisions + Ops/Plan + TargetID handle  |
+-----------------------------------------------------------------------+
| Shared protocol packages (portable)                                   |
|  asr/      WebSocket + SAMI ASR client/config (no encoder dependency) |
|  sami/     SAMI wire protocol encode/decode                           |
|  translate/ Doubao official text translation client                   |
|  device/   device registration + token retrieval                      |
+-----------------------------------------------------------------------+
```

## Dependency rules

- `internal/core/*` depends only on the Go standard library (and, for future
  orchestration packages, other portable packages). It must never import
  `internal/platform/*`, `syscall`/Windows DLL wrappers, or CGO.
- `asr`, `sami`, `translate`, and `device` stay at the top level as portable
  packages. In particular, `asr` no longer embeds the Opus encoder; PCM->Opus
  encoding is behind `audio.FrameEncoder`, implemented on Windows by
  `internal/platform/windows/opus` + `opusenc`. Orchestration in `cmd/tray`
  depends on `audio.FrameEncoder`; only the Windows entrypoint constructs the
  concrete `*opus.OpusEncoder`.
- `internal/platform/windows/*` may depend on portable core/protocol packages,
  but shared packages must never depend on it:
  - `mic` uses `internal/core/audio` for pure format/downmix/resample/frame
    logic; only COM/waveIn/waveOut plumbing, device/session enumeration, and
    the thin native mix-format pointer wrapper remain Windows-side.
  - `opus` implements `audio.FrameEncoder` and wraps `opusenc`.
  - `store` persists `internal/core/config` models to the exact same registry
    keys/values as before (including legacy migration/read-only behavior) and
    keeps autostart handling.
  - `tray` imports `internal/core/config` for models/constants and
    `internal/platform/windows/store` for registry I/O.
- `cmd/tray` is the Windows orchestration/entrypoint: ASR session and subtitle
  loops, audio capture coordination, and UI/timer wiring. Pure domain logic
  lives in `internal/core/*`.
- `internal/core/delivery` uses the opaque `delivery.TargetID` handle for input
  targets and toast anchors. Windows maps it to/from an HWND in `cmd/tray`;
  Android can map it to an `InputConnection`/window token.

## Build tags

- Every file under `internal/platform/windows/` has `//go:build windows`.
- `cmd/tray` (entry point + tests) has `//go:build windows`; its `rsrc.syso`
  stays next to it for the GUI resource build.
- Windows-only dev tools `cmd/mictest` and `cmd/transcribe` also have
  `//go:build windows` because they use Windows capture/embedded Opus.
- Portable packages (`asr`, `sami`, `translate`, `device`, `internal/core/*`,
  and portable dev tools) carry no OS build tags.

Windows build command (unchanged):

```powershell
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags "-H=windowsgui -s -w" -o doubaoime.exe ./cmd/tray/...
```

Portable verification (Linux cross-compile):

```bash
GOOS=linux go build ./asr ./sami ./translate ./device ./internal/core/...
```

`GOOS=linux go build ./...` also works cleanly because Windows-only packages
are excluded by build constraints; the explicit shared-package command above
is the canonical check.

## Behavior and runtime invariants

- Registry paths/values and backward-compatible parsing/migration are
  unchanged: credentials/hotkey/audio/subtitle/floating-ball settings remain in
  `HKCU\Software\DoubaoIME`, autostart remains in the user Run key.
- The Windows build remains a single self-contained exe with embedded
  `opus.dll` loaded from memory; no runtime files are generated.
- Subtitle formatting/translation/rotation/wrapping semantics and dictation
  delivery fallback order (inserted -> clipboard + toast -> overlay warning /
  copy failure) are preserved exactly; logic was moved with tests intact.
- Legacy error prefixes (`mic:` from core/audio, `store:` from core/config) are
  intentionally preserved for parity with existing error strings.
- Intentional internal-API breaking change: the old top-level `mic`, `opusenc`,
  `store`, and `tray` packages were moved under `internal/platform/windows/`,
  and `asr.OpusEncoder` was removed from `asr` (now
  `internal/platform/windows/opus.OpusEncoder`). This repository is an app, not
  a public library; no external-module compatibility shims are provided.

## Android implementation plan

### Product scope (agreed)

- The Android app opens directly to a settings/launcher screen with toggles
  for **enable floating ball** and **enable live subtitles**, plus the live
  subtitle source (microphone or system sound) and optional translation.
- Dictation is triggered only from the floating ball/bottom overlay; there are
  no global hotkeys and no custom IME keyboard. Keep the draggable ball,
  non-focus-stealing bottom dictation overlay, clickable finish button, and a
  persistent foreground notification instead of a system tray.
- Live subtitles reuse existing segmentation/translation/rotation/wrap logic
  and render in a click-through overlay window.
- Audio sources are limited to **microphone** (`AudioRecord`) and **system
  sound** (`AudioPlaybackCapture` + `MediaProjection` with per-session user
  consent). No per-app capture and no `process` source.
- Text delivery: AccessibilityService is an optional user-enabled setting used
  to try `ACTION_PASTE`/restricted `ACTION_SET_TEXT` into the focused editable
  field; clipboard copy + standard Toast is always the fallback. No IME.
- Settings and credentials persist in app-private SharedPreferences
  (`allowBackup=false`); tokens are never logged. Windows registry values are
  not shared.

### Portable engine and Android bridge contract

1. **Extract orchestration from `cmd/tray`** into portable state
   machines under `internal/core/engine` for dictation and subtitles behind
   explicit ports: audio capture/feed, `audio.FrameEncoder` factory, ASR client,
   translator client factory, UI/event sink, and delivery command port.
   `internal/core/engine` stays pure Go (stdlib + top-level portable packages +
   `internal/core/*`); Windows `cmd/tray` remains the Windows adapter.
   Characterization/engine tests cover dictation, subtitles, capture fallback,
   lifecycle, delivery protocol, frame boundary and subtitle loops.
   - Entrypoint/API: `engine.NewRuntime(engine.Options) (*engine.Runtime, error)`;
     required ports `Client` (runtime-owned, pre-configured with credentials and
     closed exactly once by `Runtime.Close`), `UI`, `NewEncoder`,
     `DictationCapture`, `SubtitleCapture`, `Delivery`; optional
     `DeliveryTimeout`, config loaders, `NewTranslateClient`, `Clock`.
   - Runtime methods: `StartDictation(target)`, `StopDictation()`,
     `CancelDictation()`, `ToggleSubtitle()`, `StopSubtitle()`, `Prewarm()`,
     `Close(ctx)`; all return errors (`ErrClosed`, `ErrBusy`,
     `ErrInvalidOptions`) and queries `Closed()`, `DictationState()`,
     `SubtitleActive()`, `SubtitleBusy()` exist. `Close` is idempotent, cancels
     sessions/capture/translation/prewarm/hide timers and waits for owned
     goroutines; `StopSubtitle` never restarts a run.
   - Credential registration/device I/O stays outside the engine (platform
     bridge owns it before creating the ASR client); config loaders are
     non-blocking in-memory cache reads refreshed by the platform (Windows
     registry; Android `configure(json)` JNI).
   - PCM frame contract: capture callbacks deliver exactly `engine.FrameBytes`
     (640 bytes = 16 kHz mono s16le 20 ms); arbitrary platform formats/chunks
     must go through `internal/core/audio.FrameConverter` (`PCM16MixFormat`,
     `NewFrameConverter`, `Feed`, `Reset`); engine logs/skips invalid frame
     lengths safely.
2. **JNI boundary (polling, no Go→Java callbacks):**
   - Java owns Android lifecycle/UI/capture; Go owns portable engine, ASR/SAMI,
     translation, subtitle logic and Opus (`libdoubaoime.so` linked with static
     libopus). Only a thin Go bridge package is built with
     `GOOS=android CGO_ENABLED=1` and build tag `android && cgo`; it must not
     break normal Windows/Linux `go build ./...`.
   - A dedicated Java background thread repeatedly calls a blocking native
     `pollEvent(timeoutMs)` method returning a JSON event (or null). Go pushes
     events into a thread-safe queue; it never calls Java objects from engine
     goroutines, avoiding AttachCurrentThread/GlobalRef lifecycle hazards and
     main-thread deadlocks. Java posts UI updates to the main thread.
   - Java calls synchronous native methods to send commands and audio chunks
     (copying byte arrays with bounded lifetime; no pointers retained across
     JNI calls). Go converts raw AudioRecord/AudioPlaybackCapture chunks to
     16k mono 20ms frames with `audio.FrameConverter`; capture formats are not
     assumed to be 16k mono.
   - Config/credentials cross the bridge as versioned JSON; missing
     credentials trigger bridge-side `device` registration and a `credentials`
     event for Java to store in SharedPreferences; ASR does not start before
     credentials exist. `Runtime.Close`/`CancelDictation`/`StopSubtitle` map to
     explicit JNI/service lifecycle operations so destruction cancels in-flight
     work and process restart is idempotent.
   - Dictation and subtitle are mutually exclusive (same rule as Windows:
     refuse new dictation while subtitles are active and vice versa); enforce
     in the shared Go engine/bridge and reflect UI state in Java.
   - Delivery decisions/fallback semantics stay in `internal/core/delivery`
     (`PlanFor*`, `DecideInsertion`, `DeliverDictationResult`). Engine issues
     async `DeliveryPort` commands `DeliveryCommand{ID, Kind: Foreground | Send |
     CopyClipboard, Text, Target}` with monotonic IDs and per-command timeout
     (default 10s), awaiting `DeliveryResponse{ID, Foreground, InputResult,
     Reason}`; no Go→Java callbacks. Windows implements `DeliveryPort`
     synchronously through `windowsDeliveryPort`; Android bridge queues JSON
     delivery commands (`foreground`/`try_insert`/`copy`) for Java polling and
     completes them via JNI result methods. `UI` is the single ordered route for
     overlay/toast events (`HideOverlay`, `SetLastResult`, `ToastAvailable`,
     `ShowClipboardToast`); delivery commands never hide the overlay. Java
     validates target focus/editability/password/security and returns failure
     reasons; clipboard + Toast fallback handles mismatch/failure.
   - `delivery.TargetID` is an opaque numeric bridge-owned token (never a raw
     Java object pointer; `0` = no target/clipboard-only). Windows uses HWND
     integer values; Android uses monotonic numeric tokens mapped to the
     focused target snapshot and validated at command execution time.

### Android platform and service lifecycle

- **MainActivity** (`com.dbasr.doubaoime`): launcher/settings screen with
  permission/status rows for overlay (`SYSTEM_ALERT_WINDOW`), `RECORD_AUDIO`,
  notifications (API 33+), Accessibility, plus ball/subtitle toggles; no
  hotkeys/IME.
- **Overlays**: `WindowManager` `TYPE_APPLICATION_OVERLAY` windows. Ball and
  dictation overlay use `FLAG_NOT_FOCUSABLE | FLAG_NOT_TOUCH_MODAL`; finish
  button is a separate touchable overlay or non-focus-stealing child. Click-
  through subtitle overlay uses `FLAG_NOT_TOUCHABLE | FLAG_NOT_FOCUSABLE` with
  `LayoutParams.alpha <= 0.8` and must not overlap other SAW windows from our
  UID (Android 12 untrusted-touch rule). Apps using `setHideOverlayWindows`
  can hide overlays; accept that limitation.
- **DictationService** (FGS type `microphone`, with `FOREGROUND_SERVICE` +
  `FOREGROUND_SERVICE_MICROPHONE`): started from the visible MainActivity
  when the ball is enabled and kept alive with a persistent notification
  (stop/open-settings actions). It must not start a microphone-typed FGS from
  a background overlay tap on Android 14+; idle service does not start
  `AudioRecord` until ball tap. Overlay tap starts capture + bottom overlay;
  finish button/ball tap stops capture and emits result; Java attempts
  Accessibility paste if enabled and returns to clipboard + Toast fallback.
- **SubtitleService** (FGS type `microphone` for mic or `mediaProjection` for
  system sound): system source flow from visible Activity:
  `createScreenCaptureIntent()` (API 34+ default display config) -> user
  consent -> on `RESULT_OK` start service -> `startForeground` with
  `FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION` -> `getMediaProjection()` inside
  service -> register `MediaProjection.Callback` -> `AudioPlaybackCapture`
  `AudioRecord` (the app requests mono PCM16 at 48k/44.1k/16k with fallback;
  downmix/resample/framing in Go via `audio.FrameConverter`). Consent
  is single-use/per-session; stop/lock/revocation releases AudioRecord and
  overlay, updates toggle/notification; Android 15+ screen lock may auto-stop
  projection (record as unverified on API 32/needs fresh consent). No per-app
  selection.
- **AccessibilityService** optional, default off: manifest permission
  `BIND_ACCESSIBILITY_SERVICE` + metadata XML, `canRetrieveWindowContent=true`,
  explicit user enablement in system settings. Sideloaded Android 13+ may
  require "Allow restricted settings"; do not set `isAccessibilityTool`.
  Prefer `ACTION_PASTE` to preserve cursor semantics; `ACTION_SET_TEXT` only as
  restricted fallback; verify focused editable non-password node/package;
  clipboard fallback on any failure.
- **Persistence**: SharedPreferences private config/credentials; `allowBackup=false`;
  device registration reused from `device` package via bridge; no Windows
  registry compatibility needed, but `config` default/migration rules reuse
  core models where applicable (map `DefaultInputDeviceID=0xFFFFFFFF` sentinel
  to Android default and ignore `process` source).

### Build and packaging

- Tracked reproducible scripts under `scripts/android/` bootstrap minimal
  SDK/NDK/libopus and build the raw APK pipeline into gitignored
  `.android-dev/out/`; host prerequisites are existing JDK 21, CMake/MinGW
  make, and MuMu adb only (documented in `scripts/android/README.md`). No
  Android Studio/Gradle/Kotlin/AndroidX/new emulator; no system env writes.
  - Android sources: `android/app/**` (pure Java app: `MainActivity`,
    `OverlayController`, `DictationService`, `SubtitleService`, `PcmCapture`,
    `DoubaoApp` event polling/dispatch, optional
    `accessibility/DoubaoAccessibilityService`) and `android/bridge/**`
    (Go c-shared JNI bridge `libdoubaoime.so`, all `.go` files tagged
    `//go:build android && cgo`).
  - Commands: `powershell -NoProfile -ExecutionPolicy Bypass -File
    scripts/android/bootstrap.ps1` then `... build-app.ps1`; output
    `.android-dev/out/app/doubaoime-android.apk`.
- `minSdk 31`, `compileSdk`/`targetSdk 36`; handle edge-to-edge/insets and
  predictive back in the plain-Java Activity. APK must store native `.so`
  uncompressed with all ELF `PT_LOAD` 16KB aligned, pass `zipalign -c -P 16`,
  and be signed with the local debug keystore under `.android-dev/keystore`.
- Opus uses static libopus built by the bootstrap script and linked into the
  Go c-shared JNI library; no MediaCodec Opus variance for ASR parity.
- Tests/verification: portable Go tests + Linux cross-build, raw APK build,
  MuMu Android 12/API 32 x86_64 E2E (overlay/FGS/Accessibility/MediaProjection/
  mic/system audio and zero system toolchain pollution); arm64 runtime and
  API 33+/34+/35+ behaviors must be tested on newer/real devices or explicitly
  recorded as unverified risks.
