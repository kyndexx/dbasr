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

### 构建 Windows 版

```powershell
set CGO_ENABLED=0
go build -trimpath -ldflags "-H=windowsgui -s -w" -o doubaoime.exe ./cmd/tray/...
```

> 纯 Go 构建，无需 CGO / MinGW / opus 头文件等任何第三方工具。

跨平台分层校验（Linux 交叉编译验证可移植包）：

```bash
GOOS=linux go build ./asr ./sami ./translate ./device ./internal/core/...
```

详见 [ARCHITECTURE.md](ARCHITECTURE.md)。

### 构建 Android 版

Android 工具链不安装到系统目录，全部放在 gitignored 的 `.android-dev/` 中（SDK/裁剪 NDK/libopus/Go 缓存/本地 debug 签名，可整体删除）。复用本机已有的 Go 1.26.4、JDK 21、CMake、MinGW make；不需要 Android Studio / Gradle / Kotlin / AndroidX。

```powershell
# 首次或组件缺失时下载并裁剪工具链（已存在则跳过）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/android/bootstrap.ps1

# 构建正式 APK（Java App + Go JNI 桥接 + 静态 libopus）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/android/build-app.ps1
```

输出：`.android-dev/out/app/doubaoime-android.apk`（minSdk 31 / targetSdk 36，x86_64 + arm64-v8a，16KB 页对齐，v3 debug 签名）。详细前置条件与验证项见 [scripts/android/README.md](scripts/android/README.md)。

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

### Android 版功能

- 打开即设置页：初始化状态、权限/无障碍状态、**开启悬浮球**、**开启实时字幕**、字幕来源（仅麦克风 / 系统声音）、**自动翻译为中文**。
- 不做全局快捷键、不做输入法；听写以可拖动悬浮球为主，底部悬浮窗显示状态/文字/电平并提供独立可点击的“完成”按钮；结束后优先通过可选无障碍服务粘贴到当前焦点输入框，未开启或失败则复制到剪贴板并 Toast 提示。
- 实时字幕使用点击穿透悬浮窗；系统声音通过 `MediaProjection` 每次开启时由用户点允许后以 `AudioPlaybackCapture` 采集，仅支持可被采集的媒体声音（无分应用/进程采集；DRM/禁止采集的应用无法采集；Android 15+ 锁屏可能自动停止）。
- 常驻前台通知替代系统托盘，通知内可关闭悬浮球/停止字幕；点击悬浮球开始听写、再点或点“完成”结束；服务在设置页可见时启动。
- 设置与凭证保存在应用私有 SharedPreferences（`allowBackup=false`），不记录 token/device_id 日志；无障碍为可选设置，Android 13+ 侧载若开启受限需先在系统设置允许受限设置。
- **已验证范围**：MuMu Android 12（API 32/x86_64）上的真实设备注册/就绪、设置页与权限状态、悬浮球开关/拖动/持久化/冷启动恢复、听写开始/完成、实时字幕麦克风源与系统声音 MediaProjection 授权采集、通知操作、无障碍服务绑定；以及 16KB 对齐、静态 libopus 与签名构建校验。
- **尚未在真机/新系统验证的风险**：Android 13+ `POST_NOTIFICATIONS` 运行时权限、Android 14+ 前台服务/MediaProjection 时序强制、Android 15+/16 锁屏自动停止与 16KB 页设备、arm64 真机运行、跨应用无障碍实际粘贴（含密码框/不可编辑/焦点切换回退）以及长文本悬浮窗滚动的真实语音场景。

## 项目结构

```
online_asr_go/
├── asr/                   # 可移植：WebSocket + SAMI ASR 客户端/连接配置（无编码器/Windows 依赖）
├── sami/                  # 可移植：SAMI 协议编解码
├── translate/             # 可移植：官方翻译接口客户端（批量/超时/限流退避/空译文重试）
├── device/                # 可移植：设备注册 + Token 获取
├── internal/
│   ├── core/              # 可移植核心（纯 Go，无 Windows/CGO）
│   │   ├── engine/        # 可移植听写/实时字幕状态机、生命周期、异步投递协议与 UI/采集端口
│   │   ├── audio/         # 混音格式解析/下混/重采样/PCM 帧编码/FrameConverter + FrameEncoder 接口
│   │   ├── config/        # 字幕/悬浮球/字幕音频源配置模型、默认值、归一化与解析
│   │   ├── subtitle/      # 字幕分句/分行/重叠合并/临时尾部/翻译调度缓存/软换行/轮换与静音策略
│   │   └── delivery/      # 听写结果投递决策与副作用编排（输入/剪贴板/Toast 回退）
│   └── platform/
│       └── windows/       # Windows 平台实现（//go:build windows）
│           ├── mic/       # Win32 waveIn 麦克风 + WASAPI 系统/指定进程回环采集、设备/会话枚举
│           ├── opusenc/   # 内嵌 opus.dll 的纯内存 PE 加载 + 低层 Opus 编码
│           ├── opus/      # 基于 opusenc 的 PCM→Opus 帧编码适配
│           ├── store/     # 注册表持久化：凭证/热键/开机启动/音频/字幕/悬浮球配置
│           └── tray/      # Win32 UI：悬浮窗、字幕、悬浮球、Toast、设置、托盘、剪贴板输入
├── android/
│   ├── app/               # 纯 Java Android App（设置页/悬浮球/字幕/前后台服务/无障碍/音频采集）
│   └── bridge/            # Go JNI 桥接（libdoubaoime.so，//go:build android && cgo，链接静态 libopus）
├── scripts/
│   └── android/           # 本地最小 Android 工具链引导/bootstrap 与 smoke/app 构建脚本（输出到 .android-dev/）
├── cmd/
│   ├── tray/              # Windows GUI 入口/Windows 适配器（引擎在 internal/core/engine，//go:build windows）
│   │   ├── main.go
│   │   ├── subtitle.go
│   │   └── rsrc.syso      # exe 图标/版本信息/清单资源
│   └── ...                # 辅助开发命令（asr_client/decode_frames/pcm_test/register 可移植；mictest/transcribe 为 Windows）
├── ARCHITECTURE.md        # 分层架构、依赖规则、JNI 契约与 Android 方案
├── go.mod / go.sum
├── build.bat              # Windows 构建脚本（单 GUI exe）
└── doubaoime.exe          # 预构建二进制（git 跟踪）
```

---

## 架构说明

### 分层与跨平台边界

代码按“共享可移植核心 + 平台实现 + 入口”分层，便于后续复用同一套 ASR/字幕/投递逻辑开发 Android 版本：

- 可移植协议包：`asr`、`sami`、`translate`、`device`（无 Windows/CGO 依赖）。
- 可移植核心：`internal/core/engine`、`audio`、`config`、`subtitle`、`delivery`（纯 Go，可 `GOOS=linux` 构建/测试）。
- Windows 平台：`internal/platform/windows/{mic,opusenc,opus,store,tray}` 与 `cmd/tray`，全部带 `//go:build windows` 标签；注册表键名与旧版迁移行为保持不变，`opus.dll` 仍内嵌并从内存加载。
- 详细依赖规则、构建标签与 Android 迁移步骤见 [ARCHITECTURE.md](ARCHITECTURE.md)。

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
