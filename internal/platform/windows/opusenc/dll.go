//go:build windows

package opusenc

import _ "embed"

// opusDLLBytes holds the embedded opus.dll loaded directly from memory by the
// PE loader, so nothing is extracted to disk.
//
//go:embed opus.dll
var opusDLLBytes []byte
