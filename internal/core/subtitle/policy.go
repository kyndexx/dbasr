package subtitle

import "time"

// RetryBackoff 返回字幕模式第 attempt 次重连前的等待时间：
// 200ms -> 500ms -> 1s -> 2s -> 3s 封顶，无限重试。
func RetryBackoff(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 200 * time.Millisecond
	case attempt == 2:
		return 500 * time.Millisecond
	case attempt == 3:
		return time.Second
	case attempt == 4:
		return 2 * time.Second
	default:
		return 3 * time.Second
	}
}

// RotationPolicy 定义实时字幕长时运行的会话轮换阈值。
type RotationPolicy struct {
	MinInterval     time.Duration
	HardMaxDuration time.Duration
	SoftTextRunes   int
	HardTextRunes   int
}

var DefaultRotationPolicy = RotationPolicy{
	MinInterval:     60 * time.Second,
	HardMaxDuration: 120 * time.Second,
	SoftTextRunes:   160,
	HardTextRunes:   300,
}

type RotationInput struct {
	Elapsed      time.Duration
	SegmentRunes int
	GotFinal     bool
	SilenceHeld  bool
}

type RotationDecision struct {
	Rotate bool
	Reason string
}

func EvaluateRotation(in RotationInput, p RotationPolicy) RotationDecision {
	if in.Elapsed >= p.HardMaxDuration {
		return RotationDecision{Rotate: true, Reason: "hard-duration"}
	}
	if in.SegmentRunes >= p.HardTextRunes {
		return RotationDecision{Rotate: true, Reason: "hard-text"}
	}
	if in.Elapsed >= p.MinInterval && in.SegmentRunes >= p.SoftTextRunes && (in.GotFinal || in.SilenceHeld) {
		if in.GotFinal {
			return RotationDecision{Rotate: true, Reason: "soft-text-final"}
		}
		return RotationDecision{Rotate: true, Reason: "soft-text-silence"}
	}
	return RotationDecision{}
}

// StreamChunkPolicy 定义只有流式临时尾部增长、没有服务端优化结果时的
// 主动切块策略。稳定段文本仍由旧 rotation policy 优先处理。
type StreamChunkPolicy struct {
	SoftDuration time.Duration
	HardDuration time.Duration
	SoftRunes    int
	HardRunes    int
}

// 长连续句（无句末停顿/长时间只有流式临时尾部）主动切块阈值：
// 距上个优化/提交达到 soft 且出现短停顿（或纯静音 flush）即可切；
// 达到 hard 则不再等待停顿强制切，保证 60s+ 连续语音也能渐进翻译。
const (
	subtitleStreamChunkSoftDuration = 5 * time.Second
	subtitleStreamChunkHardDuration = 8 * time.Second
	subtitleStreamChunkSoftRunes    = 80
	subtitleStreamChunkHardRunes    = 180
	subtitleStreamChunkPauseHold    = 250 * time.Millisecond
)

var DefaultStreamChunkPolicy = StreamChunkPolicy{
	SoftDuration: subtitleStreamChunkSoftDuration,
	HardDuration: subtitleStreamChunkHardDuration,
	SoftRunes:    subtitleStreamChunkSoftRunes,
	HardRunes:    subtitleStreamChunkHardRunes,
}

type StreamChunkInput struct {
	HasProvisional bool
	ProvisionalAge time.Duration
	PendingRunes   int
	SoftPauseHeld  bool
}

// EvaluateStreamChunk 判断当前是否应主动轮换以拿到服务端优化终稿：
//   - hard：存在 provisional 且达到硬时间/硬字符阈值（保证 60s+ 连续语音也有进展）；
//   - soft：存在 provisional 且达到软阈值，并检测到 250ms 短停顿（切点更干净）。
//
// 硬阈值优先于软停顿；没有 provisional 一律不切。
func EvaluateStreamChunk(in StreamChunkInput, p StreamChunkPolicy) RotationDecision {
	if !in.HasProvisional {
		return RotationDecision{}
	}
	if in.ProvisionalAge >= p.HardDuration || in.PendingRunes >= p.HardRunes {
		return RotationDecision{Rotate: true, Reason: "stream-chunk-hard"}
	}
	if (in.ProvisionalAge >= p.SoftDuration || in.PendingRunes >= p.SoftRunes) && in.SoftPauseHeld {
		return RotationDecision{Rotate: true, Reason: "stream-chunk-pause"}
	}
	return RotationDecision{}
}

const (
	subtitleSilenceEnterLevel = 0.02
	subtitleSilenceExitLevel  = 0.06
	subtitleSilenceHold       = 650 * time.Millisecond
	subtitleSilenceSoftHold   = subtitleStreamChunkPauseHold
)

// SilenceTracker 用 pcmLevel 做滞回判断：低于 enter 进入静音，
// 高于 exit 才退出静音；连续静音达到 650ms 算旧版稳定静音点，达到 250ms
// 算流式切块用的短停顿。退出静音或整体重置时两者一起清零。
type SilenceTracker struct {
	inSilence bool
	since     time.Time
	held      bool
	softHeld  bool
}

func (s *SilenceTracker) Update(level float64, now time.Time) {
	if !s.inSilence {
		if level <= subtitleSilenceEnterLevel {
			s.inSilence = true
			s.since = now
			s.held = false
			s.softHeld = false
		}
		return
	}
	if level >= subtitleSilenceExitLevel {
		s.inSilence = false
		s.held = false
		s.softHeld = false
		return
	}
	elapsed := now.Sub(s.since)
	if !s.softHeld && elapsed >= subtitleSilenceSoftHold {
		s.softHeld = true
	}
	if !s.held && elapsed >= subtitleSilenceHold {
		s.held = true
	}
}

func (s *SilenceTracker) HeldNow() bool {
	return s.inSilence && s.held
}

func (s *SilenceTracker) SoftHeldNow() bool {
	return s.inSilence && s.softHeld
}

// InSilence reports whether the tracker currently considers input silent.
func (s *SilenceTracker) InSilence() bool {
	return s.inSilence
}

func ReplayStart(boundary, oldest int64, replayFrames int) int64 {
	start := boundary - int64(replayFrames)
	if start < oldest {
		start = oldest
	}
	return start
}
