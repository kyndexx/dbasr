// Package subtitle implements platform-neutral live subtitle domain logic:
// sentence segmentation and line formatting, normalized overlap/replay
// merging, display-only provisional tails, optional Chinese translation
// scheduling/cache/retry, soft display wrapping, and rotation/stream-chunk/
// silence policies. Platform shells own audio capture, UI rendering, ASR
// connections, and timers.
package subtitle
