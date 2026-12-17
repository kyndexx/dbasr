# doubaoime-asr

豆包输入法 ASR 逆向分析 — Go 语言独立实现

无需安装豆包输入法，即可在 Windows 上通过全局热键使用语音转文字功能，实时将识别结果输入到当前焦点窗口。

> **Note:** This historical development guide predates the Windows/Android platform refactor. Directory names, file paths, and API references below describe the older pre-refactor layout. Current repository structure, dependency rules, build tags, and verification commands are documented in `README.md` and `ARCHITECTURE.md`.

---

## 快速开始

### 下载

```bash
git clone https://github.com/badafans/doubaoime-asr.git
cd doubaoime-asr
```

### 构建

```powershell
set CGO_ENABLED=0
go build -o doubaoime.exe ./cmd/tray/...
```

> 纯 Go 构建，无需 CGO / MinGW / opus 头文件等任何第三方工具。

### 运行

```powershell
.\doubaoime.exe
```

首次运行自动注册设备、创建配置文件，并自动从嵌入数据中提取 `opus.dll`。

### 使用

| 操作 | 效果 |
|------|------|
| `Alt+H` | 开始/停止录音 |
| 说话中 | 实时显示识别中间结果 |
| 停止后 | 最终结果自动输入到当前窗口 |
| `Ctrl+C` | 退出程序 |

### 自定义热键

编辑 `config.json`：

```json
{"hotkey": "Ctrl+Shift+Z"}
```

支持修饰键：`Alt`、`Ctrl`、`Shift`、`Win`  
支持键：`A`-`Z`、`0`-`9`、`F1`-`F12`、`Space`、`Enter`、`Tab` 等

---

## 项目结构

```
online_asr_go/
├── asr/                   # ASR 客户端
│   ├── client.go          # WebSocket + SAMI 协议
│   ├── config.go          # 连接参数、Session 配置
│   └── opus.go            # Opus 编码适配
├── cmd/
│   └── tray/main.go       # 主入口：热键 + 流式输入
├── device/
│   └── register.go        # 设备注册 + Token 获取
├── mic/
│   └── capture.go         # Win32 waveIn 麦克风采集
├── opusenc/
│   ├── encoder.go         # Opus 编码（syscall 动态加载）
│   └── dll.go             # opus.dll 嵌入 + 自动提取
├── sami/
│   └── frame.go           # SAMI 协议编解码
├── tray/
│   └── tray.go            # Windows UI + 剪贴板输入
├── config.json            # 热键配置
├── go.mod
└── build.bat
```

---

## 架构说明

### 协议

| 项目 | 内容 |
|------|------|
| 端点 | `wss://frontier-audio-ime-ws.doubao.com/ocean/api/v1/ws` |
| App ID | `401734` |
| 帧格式 | 自定义 protobuf-like 二进制（SAMI 帧） |
| 音频 | Opus 16kHz/20ms/Hybrid/~64kbps |
| 设备注册 | `log.snssdk.com/service/2/device_register/` |
| Token 获取 | `is.snssdk.com/service/settings/v3/` |

### 数据流

```
Alt+H → 隐藏窗口 → ASR Client (WebSocket 长连接)
  → Opus 编码 (syscall opus.dll) ← 麦克风 PCM
  → 豆包 ASR 服务器
  → 流式结果 → 悬浮窗 → 剪贴板+Ctrl+V 输入
```

### 依赖

运行时唯一的第三方文件是 `opus.dll`（435KB），已通过 `//go:embed` 打包进 exe，启动时自动释放。对其他机器完全透明。

---

## 相关文档

- `doubao_asr_dev_guide.md` — 完整开发资料
- `doubao_asr_reverse_report.md` — 逆向分析报告

---

*本软件仅供学习研究，使用豆包 ASR 服务请遵守相关法律法规。*
