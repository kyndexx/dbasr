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

## Remaining work for Android

1. **Extract session orchestration from `cmd/tray`** into portable state
   machines (suggested `internal/core/engine` for dictation and subtitle
   runtime) behind interfaces for capture, `audio.FrameEncoder`, ASR client,
   UI/overlay, and timers. Today `main.go`/`subtitle.go` still mix orchestration
   with Windows `tray` calls.
2. **Android platform packages** (suggested layout):
   ```
   internal/platform/android/
     audio/     AudioRecord mic + AudioPlaybackCapture/MediaProjection system audio
     opus/      Opus frame encoder implementation (NDK/libopus binding)
     store/     SharedPreferences/DataStore persistence + Keystore credentials
     ui/        InputMethodService (commitText), overlay/notification UI
   mobile/      gomobile bind wrapper (Init/StartDictation/Stop/StartSubtitle, callbacks)
   ```
3. **Reuse portable packages directly**: `asr` (needs no Windows APIs), `sami`,
   `translate`, `device`, `internal/core/{audio,config,subtitle,delivery}`.
   Map `delivery.Ops`/`TargetID` to Android `InputConnection`/window tokens and
   map `delivery.OverlayLevel` to Android UI states.
4. **Android audio source mapping**:
   - `config.AudioSourceMic` -> `AudioRecord`.
   - `config.AudioSourceSystem` -> `AudioPlaybackCapture` via `MediaProjection`
     with explicit user consent; playback capture is subject to app opt-out
     (e.g. `allowAudioPlaybackCapture=false` / usage flags) and DRM/protected
     content limitations. `REMOTE_SUBMIX` requires system/
     `CAPTURE_AUDIO_OUTPUT` privilege, so normal third-party apps cannot rely
     on it.
   - `config.AudioSourceProcess` -> fall back to system playback capture or
     microphone; Android has no per-process loopback equivalent.
   - Windows-origin config semantics: `config.DefaultInputDeviceID` is the
     `0xFFFFFFFF` WAVE_MAPPER sentinel, and `config.AudioSourceProcess` is a
     Windows Process Loopback source. The Android adapter must map the default
     sentinel to its own default device and fall back/ignore `process`.
5. **Opus & gomobile**: implement `audio.FrameEncoder` on Android with an
   NDK/libopus encoder. gomobile will require CGO for both the Android wrapper
   and the NDK/libopus encoder; keep `asr`, `sami`, `translate`, `device`, and
   `internal/core/*` free of cgo so they still build with `CGO_ENABLED=0` for
   tests/Linux verification.
6. **Build/CI**: keep Windows verification (`go build ./...`, `go test ./...`)
   and add Linux portable build/vet checks; add Android `GOOS=android` builds
   gated on NDK/gomobile.
