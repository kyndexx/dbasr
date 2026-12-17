// Package audio contains platform-neutral PCM format parsing, downmixing,
// resampling, and frame encoding helpers shared by desktop and mobile audio
// pipelines.
package audio

// FrameEncoder encodes fixed-duration 16-bit little-endian PCM frames into
// encoded Opus packets. Platform implementations (for example the embedded
// Windows opus.dll loader) provide concrete encoders; shared packages depend
// only on this boundary.
type FrameEncoder interface {
	// Encode compresses one PCM frame. The returned slice is owned by the
	// caller and must not be overwritten by later Encode calls.
	Encode(pcm []byte) ([]byte, error)
	// FrameSize returns the expected PCM frame size in bytes.
	FrameSize() int
	// Close releases encoder resources.
	Close()
}
