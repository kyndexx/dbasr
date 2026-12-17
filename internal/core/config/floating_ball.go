package config

// FloatingBallConfig 保存常驻悬浮球的开关与位置设置。
// 平台持久化层负责将这些字段写入各自的配置存储，不写任何文件。
type FloatingBallConfig struct {
	Enabled      bool
	PosX         int
	PosY         int
	HasCustomPos bool
}

// DefaultFloatingBallConfig 返回常驻悬浮球的默认配置（默认关闭）。
func DefaultFloatingBallConfig() FloatingBallConfig {
	return FloatingBallConfig{}
}
