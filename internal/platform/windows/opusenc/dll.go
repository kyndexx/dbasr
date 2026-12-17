//go:build windows

package opusenc

import _ "embed"

//go:embed opus.dll
var opusDLLBytes []byte

// EnsureDLL is retained for API compatibility. The embedded opus.dll is now
// loaded directly from memory by the PE loader, so nothing is extracted to disk.
func EnsureDLL() error {
	return nil
}
