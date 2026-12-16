# Repository Guidelines

## Project Structure & Module Organization

This project is a Go 1.24 module (`online_asr_go`) with no external build dependencies (CGO_ENABLED=0). The intended package layout is:

```
./
├── asr/                  # WebSocket ASR client + Opus encoding adapter
├── cmd/tray/             # Main entry point (dictation + live subtitle modes)
│   ├── main.go           # Dictation state machine / retry / preconnect
│   └── subtitle.go       # Live subtitle loop, rotation, reconnect, bounded tail
├── device/               # Device registration and token retrieval
├── mic/                  # Win32 waveIn microphone capture + input device selection
├── opusenc/              # Opus encoding via in-memory PE loader
│   ├── pe.go             # Reflective PE loader for embedded opus.dll
│   └── opus.dll          # Embedded via //go:embed, never extracted to disk
├── sami/                 # SAMI wire-protocol encode/decode
├── store/                # Registry storage: credentials/hotkey/autostart/audio/subtitle config
├── tray/                 # Windows UI (translucent overlay, subtitle, waveform, settings, mic picker, icons, clipboard)
├── go.mod / go.sum
├── build.bat             # Windows build script (single GUI exe)
├── cmd/tray/rsrc.syso    # Exe icon/version/manifest resources
└── doubaoime.exe         # Prebuilt binary (tracked in git)
```

Auxiliary development commands live under `cmd/` (`asr_client`, `decode_frames`, `mictest`, `pcm_test`, `register`, `transcribe`).

## Build, Test, and Development Commands

```powershell
# Build (pure Go, no CGO required)
set CGO_ENABLED=0
go build -o doubaoime.exe ./cmd/tray/...

# Run
.\doubaoime.exe

# Vet
go vet ./...
```

There is no test suite yet. All commands assume you are working from the repository root.

## Coding Style & Naming Conventions

- Use `go fmt` (tab indentation, 8-character tabs) before committing. Run `gofmt -l *.go` to list files needing reformatting.
- Follow standard Go naming: `camelCase` for unexported, `PascalCase` for exported identifiers.
- Package names are short, single-word, and lowercase (e.g. `sami`, `opusenc`, `tray`).
- Error handling: return errors early with `fmt.Errorf("context: %w", err)`. Avoid `log.Fatal` outside `main()`.
- Avoid CGO. Use `syscall.NewLazyDLL` for native library calls (Windows DLLs).
- The `_bash.ps1` wrapper at the project root routes shell commands through Git Bash for consistent Unix-style syntax (`ls`, `grep`, `cat`).

## Testing Guidelines

No test files exist at this time. When adding tests:

- Place them alongside the source file they test (`foo_test.go` next to `foo.go`).
- Use Go's built-in `testing` package and the table-driven test pattern.
- Run with `go test ./...`.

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
