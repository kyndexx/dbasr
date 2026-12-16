package opusenc

import (
	_ "embed"
	"os"
	"path/filepath"
)

//go:embed opus.dll
var opusDLLBytes []byte

// EnsureDLL extracts the embedded opus.dll to the executable directory
// if it does not already exist there.
func EnsureDLL() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dllPath := filepath.Join(filepath.Dir(exe), "opus.dll")

	// If already exists, skip
	if _, err := os.Stat(dllPath); err == nil {
		return nil
	}

	// Write embedded DLL
	if err := os.WriteFile(dllPath, opusDLLBytes, 0644); err != nil {
		return err
	}
	return nil
}

func init() {
	// Auto-extract on package load
	if err := EnsureDLL(); err != nil {
		// Don't panic here - the encoder will fail with a clear error
		// if the DLL is missing
	}
}
