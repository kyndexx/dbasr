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
| `Alt+H` | 开始/停止听写录音，停止后最终结果自动输入当前窗口 |
| `Ctrl+Alt+H` | 开始/停止实时字幕模式（只显示不粘贴，独立热键可改） |
| 说话中 | 底部半透明磨砂悬浮窗显示实时文字、波形与简洁状态，长文本自动平滑滚动跟随；录音时右侧提供可点击的“完成”按钮，鼠标点击与 `Alt+H` 均可结束输入（点击不抢焦点，结果仍输入原窗口） |
| 听写结果回退 | 若目标窗口已切换或粘贴失败，自动将当前结果复制到剪贴板，并在右下角弹出与悬浮窗同风格的磨砂提示小窗“窗口已切换/无法粘贴，当前内容已复制到剪贴板”；成功输入时不弹该小窗 |
| 启动提示 | 程序初始化完成并最小化到系统托盘后，右下角显示“初始化完成，已最小化到系统托盘”小窗约 3 秒后自动消失 |
| 常驻悬浮球 | 设置里可选开启（默认关闭）：主屏右下角任务栏上方显示磨砂麦克风圆球；点击开始听写并展开悬浮窗，点圆球或“完成”结束并自动收回空闲态；可拖动到任意位置并保存；点击/拖动不抢焦点，结果仍输入点击前的窗口；与右下角 Toast 自动避让 |
| 实时字幕 | 默认采集系统播放声音（可切麦克风或指定程序），持续聆听并分段轮换会话，网络波动自动重连；稳定行只显示服务端优化后的整句（一句一行，不跳动），连续无停顿语音另有底部流式临时尾巴行（约 0.5 秒即出字，不翻译，优化结果到达后替换为稳定行）；超长连续语句约 5 秒软停顿/最长 8 秒主动切块换取优化终稿，翻译随说话渐进更新，停止后自动关闭悬浮窗 |
| 自动翻译为中文 | 字幕设置里可选开启（默认关闭）：仅对优化后的完整英文句子，在收到后立即单独发送官方翻译接口（不附带历史上下文），按句缓存并保持旧译文兜底，滚出窗口后清理缓存；长句按分块渐进翻译，流式临时尾巴不送翻译，失败回退原文并重试，非流式约 0.5~1.5 秒延迟 |
| 字幕悬浮窗 | 默认 4 行滚动（可调 1~10 行）、一句一行清晰分行、超长句显示时按软标点/长度自动软换行、可直接鼠标拖动并保存位置；支持字号/行数/透明度/宽度/点击穿透/锁定设置 |
| 托盘图标 | 空闲/录音动态图标；右键菜单含实时字幕控制、复制/隐藏/清除字幕、复制上次结果、设置…、麦克风输入…、字幕输入设备…、状态/关于、退出 |
| 设置… | 配置听写/字幕热键、字幕样式/穿透/锁定/位置、开机启动 |
| 麦克风输入… | 选择听写用麦克风设备，保存到注册表并即时生效；设备无效时自动回退系统默认 |
| 字幕输入设备… | 默认系统声音，可切指定麦克风；顶部“采集指定程序声音”开关默认关闭，开启后显示正在播放的程序列表及“刷新”按钮，仅捕获所选程序进程树声音（Chrome/Edge 为该浏览器实例全部标签页；Win10 2004+ 可用，不支持/未运行/退出/采集失败自动回退系统声音并提示；选择后下次开启字幕后生效） |

语言能力：当前 ASR 为统一自动识别模型，支持中文（含方言口音）、英文及中英混输，无需切换语种；不支持日语、韩语等独立外语。

程序以无控制台窗口的 GUI 方式运行，默认不生成日志文件；排查问题时设置环境变量 `DOUBAOIME_DEBUG=1`，日志会写入 `%TEMP%\doubaoime-debug.log`。

网络波动时会自动重连并补发最近缓存音频（最多 3 次），后台会预热下一条 WebSocket 连接降低会话就绪延迟；调试日志中会输出关键时延 `[LATENCY]`。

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
│   └── tray/
│       ├── main.go        # 主入口：听写模式状态机
│       └── subtitle.go    # 实时字幕模式：分段轮换、无限重连、尾窗显示
├── device/
│   └── register.go        # 设备注册 + Token 获取
├── mic/
│   ├── capture.go         # Win32 waveIn 麦克风采集 + 指定设备采集
│   ├── system.go          # WASAPI Loopback 系统声音回环采集
│   ├── proc_loopback.go   # 指定进程树回环采集（ActivateAudioInterfaceAsync）
│   ├── proc_sessions.go   # 音频会话程序枚举/根进程解析/退出监控
│   ├── resample.go        # 混音格式解析/下混/重采样
│   └── devices.go         # 输入设备枚举/选择/默认设备检测
├── opusenc/
│   ├── encoder.go         # Opus 编码接口
│   ├── pe.go              # 内嵌 DLL 的纯内存 PE 加载器
│   ├── dll.go             # opus.dll //go:embed 嵌入数据
│   └── opus.dll           # 构建时内嵌，运行时不落盘
├── sami/
│   └── frame.go           # SAMI 协议编解码
├── store/
│   ├── store.go           # 注册表凭证/热键存储 + 旧文件只读迁移
│   ├── autostart.go       # 开机启动注册表读写
│   ├── audio.go           # 麦克风设备 ID / 字幕音频源（系统/麦克风/指定程序）存储
│   ├── floating_ball.go   # 常驻悬浮球开关与位置存储
│   └── subtitle.go        # 实时字幕配置存储
├── translate/
│   └── client.go          # 官方翻译接口客户端（批量/超时/限流退避/空译文重试）
├── tray/
│   ├── tray.go            # 主消息循环 + 托盘 + 热键 + 剪贴板输入
│   ├── overlay.go         # 半透明悬浮窗运行时/动画/滚动/字幕样式
│   ├── overlay_render.go  # 逐像素预乘 alpha 磨砂玻璃渲染 + GDI+ 文字
│   ├── overlay_finish.go  # 听写“完成”独立可点击按钮小窗
│   ├── floating_ball.go   # 常驻桌面悬浮球运行时/拖动/状态/配置
│   ├── floating_ball_render.go # 悬浮球圆形布局/麦克风/波形绘制
│   ├── toast.go           # 启动/剪贴板回退独立通知小窗运行时
│   ├── toast_render.go    # Toast 布局与磨砂玻璃合成
│   ├── subtitle.go        # 字幕模式 UI API/隐藏/清除/热键
│   ├── settings.go        # 设置窗口（听写/字幕热键、字幕样式、开机启动）+ 状态窗口
│   ├── mic.go             # 听写麦克风选择窗口
│   ├── subtitle_audio.go  # 字幕输入源选择窗口（系统声音/麦克风）
│   ├── icons.go           # 内嵌 ICO 解析与托盘图标
│   └── tray_*.ico         # 空闲/录音多尺寸图标
├── cmd/tray/rsrc.syso     # exe 图标/版本信息/清单资源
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
  → 优化后整句（实时字幕稳定行）+ 流式中间结果（实时字幕底部临时尾巴行）
  → 超长连续语句：约 5s 停顿或最长 8s 主动切块换取优化终稿，回放去重续接
  → 按句分行/长句软换行 → 圆角悬浮窗（长文本自动滚动）
  → 可选：优化后英文句子经官方翻译接口译为中文并按句缓存（临时尾巴不翻译）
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
