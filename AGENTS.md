# Repository Guidelines

## Project Structure & Module Organization

This project is a Go 1.24 module (`online_asr_go`) with no external build dependencies (CGO_ENABLED=0). It is organized into portable shared packages and Windows-only platform packages to support future **Windows + Android** dual-platform development:

```
./
├── asr/                  # Portable WebSocket ASR client + config (no Opus/Windows dependency)
├── sami/                 # Portable SAMI wire-protocol encode/decode
├── translate/            # Portable Doubao IME official text translation client (optional subtitle zh translation)
├── device/               # Portable device registration and token retrieval
├── internal/
│   ├── core/             # Portable pure-Go core (no Windows/CGO imports)
│   │   ├── audio/        # WAVE format parsing, downmix, resampling, PCM frame encoding, FrameEncoder interface
│   │   ├── config/       # Subtitle/FloatingBall/SubtitleAudio config models, defaults, normalization, parsing
│   │   ├── subtitle/     # Sentence split/format, merge/provisional tails, translation scheduler/cache, soft wrap, rotation/silence policies
│   │   └── delivery/     # Dictation delivery decisions + Ops/Plan (input/clipboard/toast fallback)
│   └── platform/
│       └── windows/      # Windows-only packages, all files //go:build windows
│           ├── mic/      # Win32 waveIn mic + WASAPI system/process loopback capture, device/session enumeration
│           ├── opusenc/  # Low-level Opus encoding via in-memory PE loader (pe.go, dll.go, opus.dll)
│           ├── opus/     # OpusEncoder adapter implementing core/audio.FrameEncoder
│           ├── store/    # Registry persistence: credentials/hotkey/autostart/audio/subtitle/floating-ball config
│           └── tray/     # Windows UI (translucent overlay, subtitle, waveform, floating ball, toast, settings, pickers, icons, clipboard)
├── cmd/
│   ├── tray/             # Windows GUI entrypoint (dictation + live subtitle modes), //go:build windows
│   │   ├── main.go       # Dictation state machine / retry / preconnect / delivery adapter
│   │   ├── subtitle.go   # Live subtitle loop, rotation, reconnect, bounded tail orchestration
│   │   └── rsrc.syso     # Exe icon/version/manifest resources
│   └── ...               # Dev tools under cmd/ (see below)
├── ARCHITECTURE.md       # Layering, dependency rules, Android migration plan
├── go.mod / go.sum
├── build.bat             # Windows build script (single GUI exe)
└── doubaoime.exe         # Prebuilt binary (tracked in git)
```

Auxiliary development commands live under `cmd/` (`asr_client`, `decode_frames`, `mictest`, `pcm_test`, `register`, `transcribe`). `mictest` and `transcribe` are Windows-tagged because they use Windows capture/embedded Opus; the others are portable.

## Build, Test, and Development Commands

```powershell
# Build (pure Go, no CGO required, single GUI exe with embedded resources)
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags "-H=windowsgui -s -w" -o doubaoime.exe ./cmd/tray/...

# Run
.\doubaoime.exe

# Test & vet
go test ./...
go vet ./...

# Portable core/protocol cross-compile check (Linux; must stay clean)
$env:GOOS = "linux"; go build ./asr ./sami ./translate ./device ./internal/core/...; Remove-Item Env:GOOS
```

All commands assume you are working from the repository root. Windows-only packages under `internal/platform/windows/`, `cmd/tray`, `cmd/mictest`, and `cmd/transcribe` carry `//go:build windows`; portable packages (`asr`, `sami`, `translate`, `device`, `internal/core/...`) must build on Linux/Android without Windows APIs or CGO.

## Coding Style & Naming Conventions

- Use `go fmt` (tab indentation, 8-character tabs) before committing. Run `gofmt -l .` to list files needing reformatting.
- Follow standard Go naming: `camelCase` for unexported, `PascalCase` for exported identifiers.
- Package names are short, single-word, and lowercase (e.g. `audio`, `config`, `subtitle`, `delivery`, `sami`, `tray`).
- Error handling: return errors early with `fmt.Errorf("context: %w", err)`. Avoid `log.Fatal` outside `main()`.
- Avoid CGO. Use `syscall.NewLazyDLL` for native library calls (Windows DLLs), only in `internal/platform/windows/*` or Windows-tagged entrypoints.
- Keep dependency direction strict: `internal/core/*` and top-level protocol packages must stay portable (no Windows/DLL/syscall-specific imports, no `internal/platform/*` imports). Platform packages may import core/protocol packages. Put Windows-only code under `internal/platform/windows/` and add `//go:build windows` to every file there (including tests).
- The `_bash.ps1` wrapper at the project root routes shell commands through Git Bash for consistent Unix-style syntax (`ls`, `grep`, `cat`).

## Testing Guidelines

Tests exist for `asr`, `device`, `sami`, `translate`, `internal/core/{audio,config,subtitle,delivery}`, `internal/platform/windows/{mic,opusenc,opus,store,tray}`, and `cmd/tray`. When adding tests:

- Place them alongside the source file they test (`foo_test.go` next to `foo.go`).
- Use Go's built-in `testing` package and the table-driven test pattern.
- Keep pure domain tests in `internal/core/*` free of Windows dependencies; keep Windows/registry/UI tests in the corresponding platform package (all files tagged `//go:build windows`).
- Registry tests in `internal/platform/windows/store` must use temporary subkeys/variables and clean up; never touch real user config.
- Run with `go test ./...`, plus the portable `GOOS=linux go build ./asr ./sami ./translate ./device ./internal/core/...` check when sharing code.

## Multi-Agent Workflow & Review Rules

This repository is developed by an orchestrating agent that splits work across parallel subagents and reviews/integrates the result:

1. **Research first when behavior is unknown.** For upstream protocol/interface questions, use a read-only research subagent (outside-repo probes allowed) before writing implementation code. Record confirmed facts vs. speculation.
2. **Disjoint file ownership per subagent.** Define exact file/directory boundaries in each brief so parallel agents never edit the same file. Shared interfaces/APIs must be specified in the brief (function names, signatures, defaults) so agents can code against the contract; transient compile failures before all pieces land are acceptable and resolved by the orchestrator.
3. **Implement + self-test in each subagent.** Subagents must run focused `go build`/`go test`, avoid touching unrelated packages, and leave no temporary files inside the repository.
4. **Orchestrator reviews and integrates.** The orchestrator inspects diffs, verifies API wiring between agents, runs `gofmt -w .`, `go build ./...`, `go test ./...`, the portable Linux cross-compile check, rebuilds the single GUI `doubaoime.exe`, and commits/pushes with a concise conventional message.
5. **Real end-to-end verification, not just compile.** Run the built exe from a fresh directory with only the exe, test hotkeys/subtitle/mic/registry behavior, capture overlay screenshots when UI changes, and confirm zero runtime files are generated. Use `DOUBAOIME_DEBUG=1` (log at `%TEMP%\doubaoime-debug.log`) for diagnostics.
6. **Clean up every temporary artifact.** All test harnesses, WAVs, screenshots, unpacked files, downloaded APKs and scripts live outside the repo (e.g. `%TEMP%\opencode\...`) and must be deleted before finishing. Remove repo leftovers such as `*.log`, `reg.json`, `config.json`, `_tmp_*.wav`, `doubaoime.exe~`; restore or delete temporary registry test values/keys (`HKCU\Software\DoubaoIME`, Run key test values). Leave `git status` clean except intended changes.
7. **Runtime zero-file contract.** The app must remain a single self-contained exe: no `config.json`/`reg.json`/log/`opus.dll` generated at runtime; credentials and settings live in `HKCU\Software\DoubaoIME`; embedded `opus.dll` is loaded from memory; logging is discarded unless `DOUBAOIME_DEBUG=1` (then only `%TEMP%\doubaoime-debug.log`).

### Known Upstream ASR Facts

- WebSocket endpoint `wss://frontier-audio-ime-ws.doubao.com/ocean/api/v1/ws`; auth uses fixed app key `OrnqKvSSrs` (current settings `asr_config.app_key` is only a default and fails routing).
- One WebSocket connection accepts only one Task; rotate/reconnect for new sessions.
- `results[0]` is the cumulative session transcript and may be revised mid-session; never treat intermediate results as append-only increments or concatenate `results[1..]` (duplicate tracks).
- Result items distinguish streaming interims (no `extra.nonstream_result`, `is_interim:true`) from server-optimized nonstream results (`extra.nonstream_result:true`, often still `is_interim:true` and cumulative across utterances) and VAD finals (`is_interim:false,is_vad_finished:true`). `ASRResult.Optimized` marks nonstream-optimized or final results. Live subtitle stable lines are driven only by `Optimized` results, one sentence per line, to avoid text jumping; streaming interims only update a display-only untranslated provisional tail below stable lines so continuous no-pause speech shows text within ~0.5s instead of waiting ~25s for server VAD/nonstream output. Non-final optimized frames can carry a raw next-segment streaming tail after `results[0]`; the ASR client strips it into `ASRResult.StreamingTail` using the raw `stream_asr_finish` track and normalized suffix match. Subtitle card default is 4 lines (range 1–10); overlay tail truncation keeps recent sentence lines rather than a fixed 400-rune window.
- Language support is a single auto-detect bilingual model: Chinese (incl. some dialect accents) + English + mixed Chinese/English; there is no language mode/parameter, and Japanese/Korean etc. are unsupported. The ASR session has no English→Chinese translation option (translation is a separate official text tool/backend).
- Long live-subtitle sessions: rotate around every ~60s or 160–300 chars (hard max 120s), `FinishSession` with ~3s timeout, replay last ~2s after reconnect with text overlap dedupe. For 50–60s+ run-on speech where only the provisional streaming tail grows, proactive stream-chunk rollover runs after the legacy rotation policy: soft `provisional age >= 5s || pendingRunes >= 80` with a 250ms soft pause (`stream-chunk-pause`), hard `age >= 8s || pendingRunes >= 180` (`stream-chunk-hard`); `pendingRunes = stable segment runes + provisional runes`. Rotation reuses `FinishSession` (3s timeout), provisional fallback, `commitSegment`/`UpdateOptimized` translation, and 100-frame replay; capture loop/encoder/history are never restarted. Streaming punctuation is unstable (can regress for seconds and produce wrong translations), so only display-only provisional tails are wrapped softly for readability (~72 Latin runes / ~36 CJK runes); translation still consumes only server-optimized text. Capture config is read once per subtitle run, and settings changes apply on next subtitle start.
- ASR itself has no translation/language options in the latest official 1.5.10 client either; official "翻译" is a separate tool calling `POST https://ime.doubao.com/api/v2/tools/translate` (currently anonymous, non-streaming JSON: `source_language=0,target_language=185,text_list=[...]`; batch response `translation_list`; rate-limit codes/empty translation need retry). Optional subtitle "自动翻译为中文" (default off, registry `SubtitleTranslateToChinese`) translates only optimized non-Chinese sentences, renders one sentence per line, dispatches each optimized complete sentence immediately without tail debounce or historical context (`UpdateOptimized`; only uncached sentence cores are sent in `text_list`), caches per-sentence translations with fuzzy fallback on ASR revisions, prunes cache/failure state for sentences scrolled out of the active window (`configured subtitle lines + 1`, default 4 lines → 5; full display history stays available for copy-all), falls back to original on error and never blocks ASR. Subtitle lines default to 4 and are configurable 1–10 in `HKCU\Software\DoubaoIME` (`SubtitleLines`, config version 3 migrates old defaults 2/3 to 4). Provisional streaming tails are never sent to the translator or translation cache. On finish/rotate if `FinishSession` returns empty, the provisional tail is merged as fallback before commit; reconnect clears provisional tail without committing. `mergeSegmentText` has a normalized (case/space/punctuation-insensitive) overlap fallback for replay overlap across rotation/reconnect.
- Official "云识别" is not an ASR engine switch: app has cloud association/input (cloud lexicon/prediction) and a local offline Android native ASR model; online cloud ASR is default and no cloud/offline toggle exists in the ASR protocol.
- Dictation overlay finish button: main overlay stays WS_EX_TRANSPARENT/click-through; a separate owned layered popup window (`DoubaoIMEOverlayBtn`, no WS_EX_TRANSPARENT) covers only the button capsule and handles WM_LBUTTON*/hover/capture with WS_EX_NOACTIVATE + MA_NOACTIVATE so clicking never steals focus from the target window. `OverlayState.Finishable` is set true only when engine enters stateRecording (`markReady`), kept across SetOverlayStatus/SetOverlayText (reconnect/mic error), cleared by UpdateOverlay/HideOverlay/ResetRecording; `finishFromButton` is stop-only and shares the stop path with `handleToggle`, while Alt+H toggle remains unchanged. Layout cache key includes Finishable; button has its own 13px/600 font and layered surface/mask cache.
- Persistent floating ball (optional setting, default off): independent layered window `DoubaoIMEFloatingBall` (WS_EX_TOOLWINDOW|TOPMOST|NOACTIVATE|LAYERED, no WS_EX_TRANSPARENT, MA_NOACTIVATE, own DPI/surface/animation timer), ~60 logical px frosted circle with microphone icon, default primary work-area bottom-right 16 logical px above taskbar; draggable (>4 logical px threshold distinguishes drag vs click; SetCapture/SetWindowPos, clamped and saved on release), left click idle starts dictation via shared `startDictationUI(true)` while clicking/recording with overlay.Finishable stops via `finishFromButton`, ignores clicks while preparing/finishing/subtitle; does not steal foreground. `App.OnStart` is now `func(target uintptr)`: UI thread captures `GetForegroundWindow()` synchronously before launching the engine goroutine so target input window is preserved for mouse-only operation. Registry `FloatingBallEnabled` (default 0), `FloatingBallPosX/PosY/HasCustomPos`; settings main page has "常驻悬浮球" toggle beside 开机启动; Toast shifts above/left of visible ball to avoid overlap.
- Notifications: independent `DoubaoIMEToast` window (own DPI/font/mask/surface/timers, WS_EX_TRANSPARENT|NOACTIVATE|TOPMOST|LAYERED, click-through, bottom-right of monitor work area, ~3s fade in/hold/out, generation-safe pending queue) shows startup toast after tray icon NIM_ADD succeeds and clipboard-fallback toast. New dictation/subtitle show dismisses toast. Dictation result delivery: any nonempty result calls SetLastResult; if target==0/foreground changed/SendTextToTarget reports not inserted, auto CopyToClipboard and show clipboard Toast (overlay hidden, Finishable/button cleared); if input succeeds show normal success overlay without toast; empty/error/no-speech paths unchanged. `SendTextToTarget` rechecks foreground after modifiers are released and immediately before SendInput, removes silent keybd_event success fallback, and returns InputInserted/InputNotInserted+reason; copy failure never shows a “copied” toast. Toast unavailable falls back to old overlay warning.
- Live subtitle audio source supports system loopback (default), microphone, or a single target process tree via Windows Process Loopback (`ActivateAudioInterfaceAsync` + `VIRTUAL_AUDIO_DEVICE_PROCESS_LOOPBACK`, activation type process loopback include-tree). Process loopback needs the COM completion handler to accept `IAgileObject`, returns `E_NOTIMPL` from `GetMixFormat` (use explicit 48kHz/2ch/f32 `WAVEFORMATEXTENSIBLE` then reuse downmix/resample to 16k mono s16le 20ms), works on Win10 19041+ attempt with official minimum 20348 (runtime failure falls back to system loopback), and captures dynamically spawned same-tree child processes (Chrome/Edge AudioService included; selects the whole browser instance, not individual tabs). Missing/exited target silently yields silence, so subtitle start validates the target and a `WaitProcessExit` watcher falls back to system loopback without setting `captureFailed`; unsupported/not-run/activation failures also fall back system (then mic) with a 2.5s warning notice that survives rotation/listening status updates via baseStatus+noticeSeq state. UI: default system sound, “采集指定程序声音” toggle (default off) reveals active audio program list with explicit “刷新” button (no F5), saved selections apply next subtitle start; registry `SubtitleAudioSource=process` + `SubtitleAudioProcessPath/PID/Start`.

## Commit & Pull Request Guidelines

This project uses conventional commits with lowercase scope prefixes:

| Prefix | Usage |
|--------|-------|
| `initial commit` | First repository commit |
| `fix:` | Bug fixes, missing files, corrections |
| `chore:` | Infrastructure, tooling, housekeeping |

Commit messages are short single-line descriptions (under 72 characters). Pull requests should include a brief summary of changes and link any related issues. No formal PR template is required.

## Agent-Specific Instructions

When generating shell commands in this repository, prefix them through the provided wrapper:

```powershell
powershell -NoProfile -File _bash.ps1 "<command>"
```

This ensures commands execute in Git Bash (`C:\Program Files\Git\bin\bash.exe`) rather than PowerShell or WSL bash, making Unix-style chaining (`&&`) and tools (`rg`, `grep`, `head`) available. The `use-gitbash` Codex skill automates this routing.
