package engine

import "math"

// pcmLevel 从 16-bit 单声道 PCM 计算 0..1 电平（带增益，无额外分配）。
func pcmLevel(pcm []byte) float64 {
	n := len(pcm) &^ 1
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i += 2 {
		v := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8)
		x := float64(v) / 32768.0
		sum += x * x
	}
	rms := math.Sqrt(sum / float64(n/2))
	level := rms * 4.0
	if level > 1 {
		level = 1
	}
	return level
}
