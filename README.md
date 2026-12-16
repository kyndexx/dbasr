# doubaoime-asr

豆包输入法 ASR 逆向分析 — Go 语言独立实现

无需安装豆包输入法，即可在 Windows 上通过全局热键使用语音转文字功能，实时将识别结果输入到当前焦点窗口。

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
go build -trimpath -ldflags "-H=windowsgui -s -w" -o doubaoime.exe ./cmd/tray/...
```

> 纯 Go 构建，无需 CGO / MinGW / opus 头文件等任何第三方工具。

### 运行

```powershell
.\doubaoime.exe
```

真正的单文件程序：首次运行自动注册设备，凭证与热键配置保存在注册表 `HKCU\Software\DoubaoIME`；`opus.dll` 直接内嵌并从内存加载，运行时不会在目录里生成任何文件。

### 使用

| 操作 | 效果 |
|------|------|
| `Alt+H` | 开始/停止录音 |
| 说话中 | 悬浮窗实时显示识别结果 |
| 停止后 | 最终结果自动输入到当前窗口（若窗口已切换则复制到剪贴板并提示） |
| 托盘图标 | 右键菜单可开始/停止录音、复制上次结果、退出 |

程序以无控制台窗口的 GUI 方式运行，默认不生成日志文件；排查问题时设置环境变量 `DOUBAOIME_DEBUG=1`，日志会写入 `%TEMP%\doubaoime-debug.log`。

### 自定义热键

默认热键为 `Alt+H`，配置保存在注册表 `HKCU\Software\DoubaoIME\Hotkey`。例如改为 `Ctrl+Shift+Z`：

```powershell
reg add "HKCU\Software\DoubaoIME" /v Hotkey /d "Ctrl+Shift+Z" /f
```

旧版本遗留的 `config.json` 会在启动时被只读导入注册表，不会被修改或重新生成。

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
│   ├── encoder.go         # Opus 编码接口
│   ├── pe.go              # 内嵌 DLL 的纯内存 PE 加载器
│   ├── dll.go             # opus.dll //go:embed 嵌入数据
│   └── opus.dll           # 构建时内嵌，运行时不落盘
├── sami/
│   └── frame.go           # SAMI 协议编解码
├── store/
│   └── store.go           # 注册表凭证/热键存储 + 旧文件只读迁移
├── tray/
│   ├── tray.go            # Windows UI + 悬浮窗滚动 + 剪贴板输入
│   ├── icons.go           # 内嵌 ICO 解析与托盘图标
│   └── tray_*.ico         # 空闲/录音多尺寸图标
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
| 设备注册 | `log-klink.zijieapi.com/service/2/device_register/` |
| 鉴权 | 固定 ASR App Key `OrnqKvSSrs` |

### 数据流

```
Alt+H → 悬浮窗立即显示 → 麦克风采集 + 建连并行
  → Opus 编码（内嵌 opus.dll 纯内存加载）← 麦克风 PCM
  → 豆包 ASR 服务器
  → 流式结果 → 圆角悬浮窗（长文本自动滚动）
  → 停止后剪贴板+Ctrl+V 输入，失败/切窗则复制并提示
```

### 依赖

发布物只有单个 `doubaoime.exe`。`opus.dll` 已通过 `//go:embed` 打包进 exe，并由纯 Go 的 PE 内存加载器直接映射调用，不释放到磁盘；设备凭证和配置存于注册表，运行时零文件生成。

---

## 相关文档

- `doubao_asr_dev_guide.md` — 完整开发资料
- `doubao_asr_reverse_report.md` — 逆向分析报告

---

*本软件仅供学习研究，使用豆包 ASR 服务请遵守相关法律法规。*
