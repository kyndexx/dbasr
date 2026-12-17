//go:build windows

package mic

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// ErrTargetProcessExited 表示 WaitProcessExit 观测到目标进程已退出。
// 进程回环采集本身在目标退出后只会继续输出静音而不报错，需依赖该信号回退。
var ErrTargetProcessExited = errors.New("mic: target process exited")

const (
	procLoopbackQueryLimitedInfo = 0x1000
	procLoopbackSynchronize      = 0x00100000

	audioSessionStateInactive = 0
	audioSessionStateActive   = 1
	audioSessionStateExpired  = 2

	th32csSnapProcess = 0x00000002
)

var (
	iidIAudioSessionManager2 = wasapiGUID{
		Data1: 0x77AA99A0, Data2: 0x1BD6, Data3: 0x484F,
		Data4: [8]byte{0x8B, 0xC7, 0x2C, 0x65, 0x4C, 0x9A, 0x9B, 0x6F},
	}
	iidIAudioSessionControl2 = wasapiGUID{
		Data1: 0xbfb7ff88, Data2: 0x7239, Data3: 0x4fc9,
		Data4: [8]byte{0x8f, 0xa2, 0x07, 0xc9, 0x50, 0xbe, 0x9c, 0x6d},
	}

	procCreateToolhelp32Snapshot  = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW           = kernel32.NewProc("Process32FirstW")
	procProcess32NextW            = kernel32.NewProc("Process32NextW")
	procOpenProcessForQuery       = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImageName = kernel32.NewProc("QueryFullProcessImageNameW")
	procGetProcessTimes           = kernel32.NewProc("GetProcessTimes")
)

// AudioProcessInfo 描述一个正在使用音频的根进程（采集目标）。
// RootPID 已合并同一 exe 路径的父子进程链（例如 Chrome 的 AudioService 子进程会归并到主浏览器进程）。
type AudioProcessInfo struct {
	RootPID   uint32
	ExePath   string
	Name      string
	Active    bool
	State     int32
	StartTime uint64
}

type procNode struct {
	PID  uint32
	PPID uint32
	Exe  string
	Path string
}

type processEntry32W struct {
	Size            uint32
	CntUsage        uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	CntThreads      uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

type fileTime struct {
	Low  uint32
	High uint32
}

func snapshotProcessTree() map[uint32]procNode {
	out := make(map[uint32]procNode)
	h, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if h == 0 || h == ^uintptr(0) {
		return out
	}
	defer procCloseHandle.Call(h)

	var pe processEntry32W
	pe.Size = uint32(unsafe.Sizeof(pe))
	r, _, _ := procProcess32FirstW.Call(h, uintptr(unsafe.Pointer(&pe)))
	for r != 0 {
		n := len(pe.ExeFile)
		for i, u := range pe.ExeFile {
			if u == 0 {
				n = i
				break
			}
		}
		out[pe.ProcessID] = procNode{
			PID:  pe.ProcessID,
			PPID: pe.ParentProcessID,
			Exe:  string(utf16.Decode(pe.ExeFile[:n])),
		}
		r, _, _ = procProcess32NextW.Call(h, uintptr(unsafe.Pointer(&pe)))
	}
	return out
}

func queryProcessImagePath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, _, _ := procOpenProcessForQuery.Call(uintptr(procLoopbackQueryLimitedInfo), 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r, _, _ := procQueryFullProcessImageName.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 || size == 0 {
		return ""
	}
	if int(size) > len(buf) {
		size = uint32(len(buf))
	}
	return string(utf16.Decode(buf[:size]))
}

func processStartTime(pid uint32) uint64 {
	if pid == 0 {
		return 0
	}
	h, _, _ := procOpenProcessForQuery.Call(uintptr(procLoopbackQueryLimitedInfo), 0, uintptr(pid))
	if h == 0 {
		return 0
	}
	defer procCloseHandle.Call(h)
	var creation, exit, kernel, user fileTime
	r, _, _ := procGetProcessTimes.Call(
		h,
		uintptr(unsafe.Pointer(&creation)),
		uintptr(unsafe.Pointer(&exit)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if r == 0 {
		return 0
	}
	return uint64(creation.Low) | uint64(creation.High)<<32
}

func normalizeProcessPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

func sameProcessPath(a, b string) bool {
	a = normalizeProcessPath(a)
	b = normalizeProcessPath(b)
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(a, b)
}

func sameExeNodes(a, b procNode) bool {
	if a.Path != "" && b.Path != "" {
		return sameProcessPath(a.Path, b.Path)
	}
	if a.Exe != "" && b.Exe != "" {
		return strings.EqualFold(strings.TrimSpace(a.Exe), strings.TrimSpace(b.Exe))
	}
	return false
}

// resolveProcessRoot 沿父进程链向上归并同 exe 路径的祖先，返回根进程 PID。
func resolveProcessRoot(pid uint32, nodes map[uint32]procNode) uint32 {
	if _, ok := nodes[pid]; !ok {
		return pid
	}
	cur := pid
	seen := map[uint32]bool{pid: true}
	for i := 0; i < 64; i++ {
		node, ok := nodes[cur]
		if !ok {
			break
		}
		parent, ok := nodes[node.PPID]
		if !ok || parent.PID == cur || seen[parent.PID] {
			break
		}
		if !sameExeNodes(node, parent) {
			break
		}
		seen[parent.PID] = true
		cur = parent.PID
	}
	return cur
}

type processPathResolver struct {
	nodes map[uint32]procNode
	cache map[uint32]string
}

func newProcessPathResolver(nodes map[uint32]procNode) *processPathResolver {
	return &processPathResolver{nodes: nodes, cache: make(map[uint32]string)}
}

func (r *processPathResolver) path(pid uint32) string {
	if p, ok := r.cache[pid]; ok {
		return p
	}
	p := queryProcessImagePath(pid)
	r.cache[pid] = p
	return p
}

func procNodeName(n procNode) string {
	if n.Path != "" {
		if base := filepath.Base(n.Path); base != "" && base != "." {
			return base
		}
	}
	if strings.TrimSpace(n.Exe) != "" {
		return n.Exe
	}
	return fmt.Sprintf("PID %d", n.PID)
}

// rootInfo 动态查询路径并归并同 exe 祖先。返回根 PID、exe 路径和显示名。
func (r *processPathResolver) rootInfo(pid uint32) (rootPID uint32, exePath, name string) {
	cur := pid
	seen := map[uint32]bool{pid: true}
	for i := 0; i < 64; i++ {
		node, ok := r.nodes[cur]
		if !ok {
			if exePath == "" {
				exePath = r.path(cur)
			}
			if name == "" {
				if exePath != "" {
					name = filepath.Base(exePath)
				} else {
					name = fmt.Sprintf("PID %d", cur)
				}
			}
			return cur, exePath, name
		}
		node.Path = r.path(cur)
		rootPID, exePath, name = cur, node.Path, procNodeName(node)
		parent, ok := r.nodes[node.PPID]
		if !ok || parent.PID == cur || seen[parent.PID] {
			return rootPID, exePath, name
		}
		parent.Path = r.path(parent.PID)
		if !sameExeNodes(node, parent) {
			return rootPID, exePath, name
		}
		seen[parent.PID] = true
		cur = parent.PID
	}
	return rootPID, exePath, name
}

func (r *processPathResolver) audioProcessInfo(pid uint32, state int32) AudioProcessInfo {
	root, path, name := r.rootInfo(pid)
	if path == "" {
		path = r.path(pid)
	}
	if name == "" {
		if path != "" {
			name = filepath.Base(path)
		} else {
			name = fmt.Sprintf("PID %d", root)
		}
	}
	return AudioProcessInfo{
		RootPID:   root,
		ExePath:   path,
		Name:      name,
		Active:    state == audioSessionStateActive,
		State:     state,
		StartTime: processStartTime(root),
	}
}

// dedupeAndSortProcesses 合并同一根 PID 的多个会话（任一 Active 即 Active），
// 并按“播放中优先、名称、PID”排序。
func dedupeAndSortProcesses(rows []AudioProcessInfo) []AudioProcessInfo {
	if len(rows) == 0 {
		return []AudioProcessInfo{}
	}
	byRoot := make(map[uint32]AudioProcessInfo, len(rows))
	for _, r := range rows {
		if r.RootPID == 0 {
			continue
		}
		merged, ok := byRoot[r.RootPID]
		if !ok {
			if r.State == 0 && r.Active {
				r.State = audioSessionStateActive
			}
			byRoot[r.RootPID] = r
			continue
		}
		if r.Active {
			merged.Active = true
			merged.State = audioSessionStateActive
		} else if merged.State == 0 && r.State > merged.State {
			merged.State = r.State
		}
		if merged.ExePath == "" {
			merged.ExePath = r.ExePath
		}
		if merged.Name == "" {
			merged.Name = r.Name
		}
		if merged.StartTime == 0 {
			merged.StartTime = r.StartTime
		}
		byRoot[r.RootPID] = merged
	}
	out := make([]AudioProcessInfo, 0, len(byRoot))
	for _, r := range byRoot {
		if r.ExePath != "" && (r.Name == "" || strings.HasPrefix(r.Name, "PID ")) {
			r.Name = filepath.Base(r.ExePath)
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		ni, nj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if ni != nj {
			return ni < nj
		}
		return out[i].RootPID < out[j].RootPID
	})
	return out
}

// selectProcessCandidate 从按 exe 路径匹配到的实例中选择一个：
// 优先有活动音频会话的实例；同类中优先启动时间/上次 PID 匹配者，最后按 PID 确定性选择。
func selectProcessCandidate(candidates []AudioProcessInfo, hintPID uint32, hintStart uint64) (AudioProcessInfo, bool) {
	if len(candidates) == 0 {
		return AudioProcessInfo{}, false
	}
	pool := make([]AudioProcessInfo, 0, len(candidates))
	for _, c := range candidates {
		if c.Active {
			pool = append(pool, c)
		}
	}
	if len(pool) == 0 {
		pool = append(pool, candidates...)
	}
	if hintStart != 0 {
		for _, c := range pool {
			if c.StartTime != 0 && c.StartTime == hintStart {
				return c, true
			}
		}
	}
	if hintPID != 0 {
		for _, c := range pool {
			if c.RootPID == hintPID {
				return c, true
			}
		}
	}
	best := pool[0]
	for _, c := range pool[1:] {
		if c.RootPID < best.RootPID {
			best = c
		}
	}
	return best, true
}

func collectEndpointAudioSessions(senum uintptr, resolver *processPathResolver, rows *[]AudioProcessInfo) {
	var count int32
	if hrFailed(comCall(senum, 3, uintptr(unsafe.Pointer(&count)))) || count <= 0 {
		return
	}
	for i := int32(0); i < count; i++ {
		var ctrl uintptr
		if hrFailed(comCall(senum, 4, uintptr(i), uintptr(unsafe.Pointer(&ctrl)))) || ctrl == 0 {
			continue
		}
		var c2 uintptr
		hr := comCall(ctrl, 0,
			uintptr(unsafe.Pointer(&iidIAudioSessionControl2)),
			uintptr(unsafe.Pointer(&c2)))
		comRelease(ctrl)
		if hrFailed(hr) || c2 == 0 {
			continue
		}
		var state int32
		stateHR := comCall(c2, 3, uintptr(unsafe.Pointer(&state)))
		if hrFailed(stateHR) || state == audioSessionStateExpired {
			comRelease(c2)
			continue
		}
		// IsSystemSoundsSession 返回 S_OK(0) 表示系统声音会话，S_FALSE(1) 表示不是。
		if sysHR := comCall(c2, 15); sysHR == 0 {
			comRelease(c2)
			continue
		}
		var pid uint32
		pidHR := comCall(c2, 14, uintptr(unsafe.Pointer(&pid)))
		comRelease(c2)
		if hrFailed(pidHR) || pid == 0 {
			continue
		}
		*rows = append(*rows, resolver.audioProcessInfo(pid, state))
	}
}

// ListAudioProcesses 枚举所有活动渲染端点上正在使用/保留音频会话的进程。
// 过滤系统声音与过期/无效 PID 会话；同一 exe 父子链合并到根进程并按 RootPID 去重。
func ListAudioProcesses() ([]AudioProcessInfo, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	comOwned, err := wasapiCoInitialize()
	if err != nil {
		return nil, err
	}
	if comOwned {
		defer procCoUninitialize.Call()
	}

	var enumerator uintptr
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		uintptr(clsCtxAll),
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enumerator)),
	)
	if hrFailed(hr) || enumerator == 0 {
		return nil, fmt.Errorf("mic: create MMDeviceEnumerator failed (HRESULT %s)", formatHRESULT(hr))
	}
	defer comRelease(enumerator)

	var coll uintptr
	hr = comCall(enumerator, 3, uintptr(eRender), 1, uintptr(unsafe.Pointer(&coll)))
	if hrFailed(hr) || coll == 0 {
		return nil, fmt.Errorf("mic: enumerate active render endpoints failed (HRESULT %s)", formatHRESULT(hr))
	}
	defer comRelease(coll)

	var endpointCount uint32
	if hrFailed(comCall(coll, 3, uintptr(unsafe.Pointer(&endpointCount)))) {
		return nil, fmt.Errorf("mic: get render endpoint count failed")
	}

	resolver := newProcessPathResolver(snapshotProcessTree())
	rows := make([]AudioProcessInfo, 0)
	for i := uint32(0); i < endpointCount; i++ {
		var dev uintptr
		if hrFailed(comCall(coll, 4, uintptr(i), uintptr(unsafe.Pointer(&dev)))) || dev == 0 {
			continue
		}
		var mgr uintptr
		hr = comCall(dev, 3,
			uintptr(unsafe.Pointer(&iidIAudioSessionManager2)),
			uintptr(clsCtxAll),
			0,
			uintptr(unsafe.Pointer(&mgr)),
		)
		comRelease(dev)
		if hrFailed(hr) || mgr == 0 {
			continue
		}
		var senum uintptr
		hr = comCall(mgr, 5, uintptr(unsafe.Pointer(&senum)))
		comRelease(mgr)
		if hrFailed(hr) || senum == 0 {
			continue
		}
		collectEndpointAudioSessions(senum, resolver, &rows)
		comRelease(senum)
	}
	return dedupeAndSortProcesses(rows), nil
}

// ResolveAudioProcess 按保存的 exe 路径与 PID/启动时间提示解析当前可采集的根进程。
// 精确提示匹配优先；否则按 exe 路径扫描运行中进程并规范化为同 exe 根进程，
// 优先活动音频会话实例；找不到时返回 ok=false, nil。
func ResolveAudioProcess(path string, hintPID uint32, hintStart uint64) (AudioProcessInfo, bool, error) {
	target := normalizeProcessPath(path)
	if target == "" {
		return AudioProcessInfo{}, false, nil
	}
	nodes := snapshotProcessTree()
	resolver := newProcessPathResolver(nodes)

	// 1) 精确提示：PID 仍存活、路径与创建时间匹配，直接规范化为根进程。
	// 不依赖快照是否包含该 PID（快照失败时仍可按提示校验）。
	if hintPID != 0 {
		full := resolver.path(hintPID)
		if sameProcessPath(full, target) && (hintStart == 0 || processStartTime(hintPID) == hintStart) {
			root, rootPath, name := resolver.rootInfo(hintPID)
			if rootPath == "" {
				rootPath = full
			}
			if name == "" {
				name = filepath.Base(rootPath)
			}
			return AudioProcessInfo{
				RootPID:   root,
				ExePath:   rootPath,
				Name:      name,
				Active:    false,
				StartTime: processStartTime(root),
			}, true, nil
		}
	}

	// 2) 扫描所有同 exe 名的进程并核验完整路径。
	targetBase := filepath.Base(target)
	seen := make(map[uint32]bool)
	candidates := make([]AudioProcessInfo, 0, 2)
	for pid, node := range nodes {
		if pid == 0 {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(node.Exe), targetBase) {
			continue
		}
		full := resolver.path(pid)
		if !sameProcessPath(full, target) {
			continue
		}
		root, rootPath, name := resolver.rootInfo(pid)
		if seen[root] {
			continue
		}
		seen[root] = true
		if rootPath == "" {
			rootPath = full
		}
		if name == "" {
			name = filepath.Base(rootPath)
		}
		candidates = append(candidates, AudioProcessInfo{
			RootPID:   root,
			ExePath:   rootPath,
			Name:      name,
			StartTime: processStartTime(root),
		})
	}
	if len(candidates) == 0 {
		return AudioProcessInfo{}, false, nil
	}

	// 3) 用活动音频会话标记候选，优先选择正在播放的实例。
	if active, err := ListAudioProcesses(); err == nil && len(active) > 0 {
		activeRoots := make(map[uint32]bool, len(active))
		for _, p := range active {
			activeRoots[p.RootPID] = true
		}
		for i := range candidates {
			if activeRoots[candidates[i].RootPID] {
				candidates[i].Active = true
				candidates[i].State = audioSessionStateActive
			}
		}
	}
	selected, ok := selectProcessCandidate(candidates, hintPID, hintStart)
	if !ok {
		return AudioProcessInfo{}, false, nil
	}
	return selected, true, nil
}

// WaitProcessExit 等待目标根进程退出。进程退出返回 ErrTargetProcessExited；
// ctx 取消返回 ctx.Err()；打开进程/等待失败返回其他错误。
func WaitProcessExit(ctx context.Context, pid uint32) error {
	if pid == 0 {
		return fmt.Errorf("mic: invalid process id 0")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h, _, callErr := procOpenProcessForQuery.Call(
		uintptr(procLoopbackSynchronize|procLoopbackQueryLimitedInfo),
		0,
		uintptr(pid),
	)
	if h == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == 87 {
			return ErrTargetProcessExited
		}
		return fmt.Errorf("mic: open process %d for exit wait: %w", pid, callErr)
	}
	defer procCloseHandle.Call(h)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, _, _ := procWaitForSingleObject.Call(h, 100)
		switch uint32(r) {
		case WAIT_OBJECT_0:
			return ErrTargetProcessExited
		case WAIT_TIMEOUT:
			continue
		default:
			return fmt.Errorf("mic: wait process %d exit failed (code 0x%X)", pid, uint32(r))
		}
	}
}
