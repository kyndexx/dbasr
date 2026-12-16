package asr

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"online_asr_go/sami"

	"github.com/gorilla/websocket"
)

type ResponseType int

const (
	RespTaskStarted ResponseType = iota
	RespSessionStarted
	RespSessionFinished
	RespInterimResult
	RespFinalResult
	RespHeartbeat
	RespError
)

type ASRResult struct {
	Type    ResponseType
	Text    string
	IsFinal bool
	// Optimized 为 true 表示该结果是服务端优化/定稿后的文本：
	// 包括 extra.nonstream_result=true 的优化非流式结果，以及终稿（VAD 终稿或旧版终稿）。
	// 字幕模式只展示/翻译 Optimized 的结果；普通流式中间结果（is_interim=true 且无 nonstream_result）为 false。
	Optimized bool
	// StreamingTail 仅非终稿的 Optimized 帧可能携带：从 results[0] 累计优化文本末尾
	// 剥离出的下一段原始流式尾部（不属于稳定整句，不能送入翻译缓存）。
	StreamingTail string
	Error         string
	// ConnID 标识产生该结果的连接代次，用于丢弃旧连接残留事件。
	ConnID uint64
}

// ErrSendQueueFull 表示音频发送队列已满（网络写入阻塞时用于丢弃最新音频帧）。
var ErrSendQueueFull = errors.New("send queue full")

// 预热连接最长可复用时间；超过后视为过期，重新拨号。
const warmConnMaxAge = 30 * time.Second

type Client struct {
	cfg           *Config
	mu            sync.Mutex
	dialGate      chan struct{} // 可取消的串行化拨号闸门，避免 Warmup 与 StartSession 同时拨号
	conn          *websocket.Conn
	writeCh       chan []byte
	connGen       uint64 // 每次成功安装连接递增
	activeGen     uint64 // 当前有效连接代次；0 表示无有效连接
	connAt        time.Time
	taskID        string
	used          bool // 当前连接是否已经发起过 Task（同一连接不能重复 StartTask）
	sessionActive bool // 当前是否处于活跃会话（防止 Warmup 关闭会话中的连接）
	resultCh      chan ASRResult
	closeOnce     sync.Once
	done          chan struct{}
	tlsCache      tls.ClientSessionCache
	warmupBusy    atomic.Bool
}

func NewClient(cfg *Config) *Client {
	return &Client{
		cfg:      cfg,
		dialGate: make(chan struct{}, 1),
		resultCh: make(chan ASRResult, 256),
		done:     make(chan struct{}),
		tlsCache: tls.NewLRUClientSessionCache(8),
	}
}

func uuid() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func closeConnPair(conn *websocket.Conn, ch chan []byte) {
	if conn != nil {
		conn.Close()
	}
	if ch != nil {
		close(ch)
	}
}

// detachLocked 解除当前连接所有权，调用者负责安全关闭返回的 conn/ch。
func (c *Client) detachLocked() (*websocket.Conn, chan []byte) {
	conn := c.conn
	ch := c.writeCh
	c.conn = nil
	c.writeCh = nil
	c.taskID = ""
	c.used = false
	c.sessionActive = false
	c.activeGen = 0
	return conn, ch
}

func (c *Client) resetConnection() {
	c.mu.Lock()
	conn, ch := c.detachLocked()
	c.mu.Unlock()
	closeConnPair(conn, ch)
}

// Reset 主动关闭并清理当前连接（会话结束/失败后调用，确保不会残留旧任务连接）。
func (c *Client) Reset() {
	c.resetConnection()
}

func (c *Client) acquireDial(ctx context.Context) error {
	select {
	case c.dialGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return errors.New("client closed")
	}
}

func (c *Client) releaseDial() {
	<-c.dialGate
}

func (c *Client) dial(ctx context.Context) (*websocket.Conn, error) {
	select {
	case <-c.done:
		return nil, errors.New("client closed")
	default:
	}

	wsURL := c.cfg.WsURL()
	log.Printf("[CONNECT] %s", wsURL)

	dialer := &websocket.Dialer{
		HandshakeTimeout: time.Duration(c.cfg.ConnectTimeout) * time.Second,
		TLSClientConfig: &tls.Config{
			ClientSessionCache: c.tlsCache,
		},
	}

	hdrs := c.cfg.Headers()
	httpHeader := http.Header{}
	for k, v := range hdrs {
		httpHeader.Set(k, v)
	}

	conn, _, err := dialer.DialContext(ctx, wsURL, httpHeader)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	return conn, nil
}

// installConn 安装新连接并启动读写循环；返回连接代次，0 表示客户端已关闭。
func (c *Client) installConn(conn *websocket.Conn, used bool) uint64 {
	writeCh := make(chan []byte, 256)
	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		conn.Close()
		return 0
	default:
	}
	oldConn := c.conn
	oldCh := c.writeCh
	c.connGen++
	gen := c.connGen
	c.conn = conn
	c.writeCh = writeCh
	c.activeGen = gen
	c.connAt = time.Now()
	c.used = used
	c.sessionActive = used
	c.taskID = ""
	c.mu.Unlock()

	closeConnPair(oldConn, oldCh)
	go c.readLoop(gen, conn)
	go c.writeLoop(gen, conn, writeCh)
	return gen
}

// Warmup 在后台/调用方 goroutine 中预先建立一条干净连接，供下一次 StartSession 复用。
// 若已有连接（预热完成或会话进行中）则立即返回；dialGate 保证与 StartSession 不会并发拨号。
func (c *Client) Warmup(ctx context.Context) {
	if !c.warmupBusy.CompareAndSwap(false, true) {
		return
	}
	defer c.warmupBusy.Store(false)
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[RECOVER] Warmup: %v", r)
		}
	}()

	if err := c.acquireDial(ctx); err != nil {
		return
	}
	defer c.releaseDial()

	c.mu.Lock()
	if c.conn != nil {
		if c.sessionActive || (!c.used && time.Since(c.connAt) <= warmConnMaxAge) {
			c.mu.Unlock()
			return
		}
		// 上次会话遗留连接或过期空闲连接：替换掉
		oldConn, oldCh := c.detachLocked()
		c.mu.Unlock()
		closeConnPair(oldConn, oldCh)
	} else {
		c.mu.Unlock()
	}

	conn, err := c.dial(ctx)
	if err != nil {
		select {
		case <-c.done:
		default:
			log.Printf("[WARMUP] failed: %v", err)
		}
		return
	}
	if c.installConn(conn, false) == 0 {
		return
	}
	log.Printf("[WARMUP] connection prepared")
}

func (c *Client) EnsureConnected(ctx context.Context) error {
	c.mu.Lock()
	connected := c.conn != nil
	c.mu.Unlock()
	if connected {
		return nil
	}
	return c.Connect(ctx)
}

// Connect 强制建立一条全新连接（旧连接失效并关闭）。
func (c *Client) Connect(ctx context.Context) error {
	if err := c.acquireDial(ctx); err != nil {
		return err
	}
	defer c.releaseDial()

	c.mu.Lock()
	oldConn, oldCh := c.detachLocked()
	c.mu.Unlock()
	closeConnPair(oldConn, oldCh)

	conn, err := c.dial(ctx)
	if err != nil {
		return err
	}
	if c.installConn(conn, false) == 0 {
		return errors.New("client closed")
	}
	return nil
}

// prepareForSession 优先复用预连接；否则在 dialGate 下拨新连接并标记为已使用。
// reused=true 表示复用了预先建立的连接（握手失败时允许快速换新连接重试一次）。
func (c *Client) prepareForSession(ctx context.Context) (reused bool, err error) {
	c.mu.Lock()
	if c.conn != nil && !c.used && time.Since(c.connAt) <= warmConnMaxAge {
		c.used = true
		c.sessionActive = true
		c.mu.Unlock()
		return true, nil
	}
	c.mu.Unlock()

	if err := c.acquireDial(ctx); err != nil {
		return false, err
	}
	defer c.releaseDial()

	c.mu.Lock()
	if c.conn != nil && !c.used && time.Since(c.connAt) <= warmConnMaxAge {
		c.used = true
		c.sessionActive = true
		c.mu.Unlock()
		return true, nil
	}
	oldConn, oldCh := c.detachLocked()
	c.mu.Unlock()
	closeConnPair(oldConn, oldCh)

	conn, err := c.dial(ctx)
	if err != nil {
		return false, err
	}
	if c.installConn(conn, true) == 0 {
		return false, errors.New("client closed")
	}
	return false, nil
}

func (c *Client) readLoop(gen uint64, conn *websocket.Conn) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[RECOVER] readLoop: %v", r)
		}
	}()
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			select {
			case <-c.done:
				return
			default:
			}
			// 已经切换到新连接时，旧连接的关闭/错误不能影响当前会话
			c.mu.Lock()
			if c.conn != conn || c.activeGen != gen {
				c.mu.Unlock()
				return
			}
			wasUsed := c.used
			ch := c.writeCh
			c.conn = nil
			c.writeCh = nil
			c.used = false
			c.sessionActive = false
			if !wasUsed {
				c.activeGen = 0
			}
			c.mu.Unlock()
			conn.Close()
			if ch != nil {
				close(ch)
			}
			log.Printf("[CONN] Connection lost: %v", err)
			if wasUsed {
				c.pushResult(ASRResult{
					Type:   RespError,
					Error:  fmt.Sprintf("connection lost: %v", err),
					ConnID: gen,
				})
			}
			return
		}
		c.mu.Lock()
		current := c.conn == conn && c.activeGen == gen
		c.mu.Unlock()
		if !current {
			return
		}
		c.handleMessage(gen, msg)
	}
}

func (c *Client) writeLoop(gen uint64, conn *websocket.Conn, ch <-chan []byte) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[RECOVER] writeLoop: %v", r)
		}
	}()
	for {
		select {
		case <-c.done:
			return
		case data, ok := <-ch:
			if !ok {
				return
			}
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
				c.mu.Lock()
				current := c.conn == conn && c.activeGen == gen
				c.mu.Unlock()
				if current {
					log.Printf("[WRITE] send failed: %v", err)
				}
				conn.Close()
				return
			}
		}
	}
}

func (c *Client) pushResult(r ASRResult) {
	stale := func() bool {
		if r.ConnID == 0 {
			return false
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return r.ConnID != c.activeGen
	}
	if stale() {
		return
	}
	select {
	case c.resultCh <- r:
		return
	default:
	}
	// 中间结果可以丢弃（只保留最新即可），控制事件和终稿不能静默丢弃
	if r.Type == RespInterimResult {
		return
	}
	for {
		select {
		case c.resultCh <- r:
			return
		case <-c.done:
			return
		case <-time.After(50 * time.Millisecond):
			// 旧连接在阻塞期间被替换时及时退出，避免 goroutine 泄漏
			if stale() {
				return
			}
		}
	}
}

type asrResultTrack struct {
	Text            string   `json:"text"`
	IsInterim       *bool    `json:"is_interim"`
	IsVADFinished   *bool    `json:"is_vad_finished"`
	StreamASRFinish *bool    `json:"stream_asr_finish"`
	StartTime       *float64 `json:"start_time"`
	EndTime         *float64 `json:"end_time"`
	Extra           struct {
		NonstreamResult bool `json:"nonstream_result"`
		SeqID           int  `json:"seq_id"`
	} `json:"extra"`
}

type asrNormalizedText struct {
	runes  []rune
	starts []int
	ends   []int
}

func normalizeASRMatch(s string) asrNormalizedText {
	var out asrNormalizedText
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if size <= 0 {
			size = 1
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out.runes = append(out.runes, unicode.ToLower(r))
			out.starts = append(out.starts, i)
			out.ends = append(out.ends, i+size)
		}
		i += size
	}
	return out
}

// splitStreamingTail 从优化累计文本 cumulative 末尾剥离出原始流式尾部 rawTail。
// 比较时忽略大小写/空白/标点，但切点保留累计文本原有标点与格式。
func splitStreamingTail(cumulative, rawTail string) (clean, tail string, ok bool) {
	rawNorm := normalizeASRMatch(rawTail).runes
	if len(rawNorm) == 0 {
		return "", "", false
	}
	cumNorm := normalizeASRMatch(cumulative)
	if len(cumNorm.runes) < len(rawNorm) {
		return "", "", false
	}
	offset := len(cumNorm.runes) - len(rawNorm)
	for i := range rawNorm {
		if cumNorm.runes[offset+i] != rawNorm[i] {
			return "", "", false
		}
	}
	cut := cumNorm.starts[offset]
	clean = strings.TrimRight(cumulative[:cut], " \t\r\n")
	tail = strings.TrimLeft(strings.TrimRight(cumulative[cut:], " \t\r\n"), " \t\r\n")
	if tail == "" || len(normalizeASRMatch(clean).runes) == 0 {
		return "", "", false
	}
	return clean, tail, true
}

// extractStreamingTail 检查 results[1:] 中的原始流式轨，并结合优化分段轨的
// 结束时间做边界安全校验；仅非终稿 Optimized 帧调用。
func extractStreamingTail(results []asrResultTrack, cumulative string) (string, string) {
	if len(results) < 2 {
		return cumulative, ""
	}
	hasOptSegEnd := false
	var optSegEnd float64
	for _, track := range results[1:] {
		if track.Extra.NonstreamResult && track.StreamASRFinish != nil && track.EndTime != nil {
			if !hasOptSegEnd || *track.EndTime > optSegEnd {
				optSegEnd = *track.EndTime
				hasOptSegEnd = true
			}
		}
	}

	candIdx := -1
	candHasStart := false
	var candStart float64
	for i := 1; i < len(results); i++ {
		track := results[i]
		if track.StreamASRFinish == nil || track.Extra.NonstreamResult || track.Text == "" {
			continue
		}
		if track.IsVADFinished != nil && *track.IsVADFinished {
			continue
		}
		if candIdx < 0 {
			candIdx = i
			candHasStart = track.StartTime != nil
			if track.StartTime != nil {
				candStart = *track.StartTime
			}
			continue
		}
		if track.StartTime != nil && (!candHasStart || *track.StartTime > candStart) {
			candIdx = i
			candHasStart = true
			candStart = *track.StartTime
		}
	}
	if candIdx < 0 {
		return cumulative, ""
	}
	if hasOptSegEnd && (!candHasStart || candStart < optSegEnd-0.01) {
		return cumulative, ""
	}
	clean, tail, ok := splitStreamingTail(cumulative, results[candIdx].Text)
	if !ok {
		return cumulative, ""
	}
	return clean, tail
}

func (c *Client) handleMessage(gen uint64, raw []byte) {
	fr, err := sami.DecodeResponse(raw)
	if err != nil {
		log.Printf("[DECODE ERROR] %v", err)
		return
	}

	switch fr.Event {
	case "TaskStarted":
		log.Printf("[TASK] Started: task=%s", fr.RequestID)
		c.pushResult(ASRResult{Type: RespTaskStarted, ConnID: gen})

	case "SessionStarted":
		log.Printf("[SESSION] Started")
		c.pushResult(ASRResult{Type: RespSessionStarted, ConnID: gen})

	case "SessionFinished":
		log.Printf("[SESSION] Finished")
		c.pushResult(ASRResult{Type: RespSessionFinished, ConnID: gen})

	case "TaskFailed", "SessionFailed":
		msg := fmt.Sprintf("server error: %s (%s)", fr.Event, fr.StatusText)
		log.Printf("[ERROR] %s", msg)
		c.pushResult(ASRResult{Type: RespError, Error: msg, ConnID: gen})

	default:
		if fr.PayloadJSON == "" {
			return
		}

		var resp struct {
			Results []asrResultTrack `json:"results"`
			Extra   struct {
				PacketNumber int  `json:"packet_number"`
				VADStart     bool `json:"vad_start"`
			} `json:"extra"`
		}
		if err := json.Unmarshal([]byte(fr.PayloadJSON), &resp); err != nil {
			log.Printf("[PARSE ERROR] %v: %s", err, fr.PayloadJSON[:min(200, len(fr.PayloadJSON))])
			return
		}

		// 服务端现在会返回多轨结果：
		// results[0] 是整段会话的累计文本（带标点、会持续修正），
		// results[1..] 是按分句/多遍解码的重复轨道。只取第一条，避免
		// 重复上屏和中间结果回退。
		if len(resp.Results) == 0 {
			return
		}
		r := resp.Results[0]
		if r.Text == "" {
			return
		}

		isInterim := r.IsInterim == nil || *r.IsInterim
		isVADFinished := r.IsVADFinished != nil && *r.IsVADFinished
		// 只有 “非中间结果 且 VAD 已结束（或旧服务端未提供该字段）” 才是终稿。
		// 中途的 three-pass/nonstream 结果虽然文本已定稿，仍会随下一句被
		// 重新加标点，不能当成最终结果提交。
		isFinal := !isInterim && (isVADFinished || r.IsVADFinished == nil)
		// Optimized 标识服务端优化后的结果（供字幕模式只展示/翻译优化文本）：
		// 终稿或 extra.nonstream_result=true 的优化非流式结果；优化非流式结果
		// （is_interim=true）仍可能被下一句修正，因此不改变 isFinal 语义。
		optimized := isFinal || r.Extra.NonstreamResult
		streamingTail := ""
		if optimized && !isFinal {
			if clean, tail := extractStreamingTail(resp.Results, r.Text); tail != "" {
				r.Text = clean
				streamingTail = tail
			}
		}
		if isFinal {
			log.Printf("[FINAL] %d chars", len([]rune(r.Text)))
			c.pushResult(ASRResult{Type: RespFinalResult, Text: r.Text, IsFinal: true, Optimized: optimized, ConnID: gen})
		} else {
			c.pushResult(ASRResult{Type: RespInterimResult, Text: r.Text, IsFinal: false, Optimized: optimized, StreamingTail: streamingTail, ConnID: gen})
		}
	}
}

// sendBinary 将消息放入当前连接的单 writer 队列。
// timeout <= 0 时非阻塞入队（音频帧用，队列满返回 ErrSendQueueFull）；
// timeout > 0 时等待队列空位（控制消息用）。
func (c *Client) sendBinary(data []byte, timeout time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil || c.writeCh == nil {
		return fmt.Errorf("not connected")
	}
	ch := c.writeCh
	if timeout <= 0 {
		select {
		case ch <- data:
			return nil
		default:
			return ErrSendQueueFull
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ch <- data:
		return nil
	case <-timer.C:
		return fmt.Errorf("send timeout")
	case <-c.done:
		return fmt.Errorf("client closed")
	}
}

func (c *Client) drainResults() {
	for {
		select {
		case <-c.resultCh:
		default:
			return
		}
	}
}

func (c *Client) waitForResult(ctx context.Context, connID uint64, expected ResponseType, timeout time.Duration) (ASRResult, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return ASRResult{}, ctx.Err()
		case <-c.done:
			return ASRResult{}, errors.New("client closed")
		case <-timer.C:
			return ASRResult{}, fmt.Errorf("timeout waiting for %v", expected)
		case r := <-c.resultCh:
			// 忽略旧连接残留在队列里的事件
			if r.ConnID != 0 && r.ConnID != connID {
				continue
			}
			if r.Type == expected {
				return r, nil
			}
			if r.Type == RespError {
				return r, fmt.Errorf("%s", r.Error)
			}
			if r.Type == RespInterimResult || r.Type == RespHeartbeat {
				continue
			}
			// 其它非预期事件忽略，避免把旧事件误当作握手成功
		}
	}
}

func (c *Client) startSessionOnConn(ctx context.Context, gen uint64) error {
	// 清掉上一轮失败/关闭残留的事件，避免被本轮 waitForResult 误消费
	c.drainResults()

	taskID := uuid()
	c.mu.Lock()
	if c.conn == nil || !c.used || c.activeGen != gen {
		c.mu.Unlock()
		return fmt.Errorf("not connected")
	}
	c.taskID = taskID
	c.mu.Unlock()
	log.Printf("[TASK] taskID=%s", taskID)

	if err := c.sendBinary(sami.EncodeStartTask(c.cfg.Token, taskID), 5*time.Second); err != nil {
		return fmt.Errorf("send StartTask: %w", err)
	}
	if _, err := c.waitForResult(ctx, gen, RespTaskStarted, 10*time.Second); err != nil {
		return fmt.Errorf("StartTask: %w", err)
	}

	sessionJSON := c.cfg.SessionConfigJSON()
	if err := c.sendBinary(sami.EncodeStartSession(c.cfg.Token, taskID, []byte(sessionJSON)), 5*time.Second); err != nil {
		return fmt.Errorf("send StartSession: %w", err)
	}
	if _, err := c.waitForResult(ctx, gen, RespSessionStarted, 10*time.Second); err != nil {
		return fmt.Errorf("StartSession: %w", err)
	}
	return nil
}

func (c *Client) StartSession(ctx context.Context) error {
	for attempt := 0; attempt < 2; attempt++ {
		reused, err := c.prepareForSession(ctx)
		if err != nil {
			return err
		}
		c.mu.Lock()
		gen := c.activeGen
		c.mu.Unlock()
		if gen == 0 {
			if attempt == 0 {
				continue
			}
			return fmt.Errorf("not connected")
		}

		err = c.startSessionOnConn(ctx, gen)
		if err == nil {
			log.Printf("[READY] Session ready, start speaking...")
			return nil
		}

		// 握手失败：丢弃该连接，避免残留状态影响下一次尝试
		c.resetConnection()
		if ctx.Err() != nil {
			return err
		}
		if reused && attempt == 0 {
			// 预连接可能已被服务器空闲回收或刚好断开，快速换一条新连接重试一次
			log.Printf("[RETRY] prepared connection handshake failed: %v", err)
			continue
		}
		return err
	}
	return fmt.Errorf("start session failed")
}

func (c *Client) SendOpusFrame(frameData []byte, frameState int, timestampMS int64) error {
	c.mu.Lock()
	taskID := c.taskID
	c.mu.Unlock()
	if taskID == "" {
		return fmt.Errorf("no active session")
	}
	msg := sami.EncodeTaskRequest(taskID, timestampMS, frameState, frameData)
	return c.sendBinary(msg, 0)
}

func (c *Client) FinishSession(ctx context.Context) (string, error) {
	c.mu.Lock()
	taskID := c.taskID
	gen := c.activeGen
	c.taskID = ""
	c.mu.Unlock()
	if taskID == "" {
		return "", fmt.Errorf("no active session")
	}
	// 一条连接只能承载一个 Task，FinishSession 结束后即可关闭，供预热下一条连接
	defer c.resetConnection()

	log.Printf("[FINISH] Sending FinishSession...")
	if err := c.sendBinary(sami.EncodeFinishSession(c.cfg.Token, taskID), 5*time.Second); err != nil {
		return "", fmt.Errorf("send FinishSession: %w", err)
	}

	var finalTexts []string
	latestInterim := ""
	timeout := time.After(15 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return finishText(finalTexts, latestInterim), ctx.Err()
		case <-c.done:
			return finishText(finalTexts, latestInterim), errors.New("client closed")
		case <-timeout:
			return finishText(finalTexts, latestInterim), nil
		case r := <-c.resultCh:
			if r.ConnID != 0 && r.ConnID != gen {
				continue
			}
			switch r.Type {
			case RespFinalResult:
				finalTexts = append(finalTexts, r.Text)
			case RespInterimResult:
				if r.Text != "" {
					latestInterim = r.Text
				}
			case RespSessionFinished:
				return finishText(finalTexts, latestInterim), nil
			case RespError:
				return finishText(finalTexts, latestInterim), fmt.Errorf("%s", r.Error)
			}
		}
	}
}

func finishText(finalTexts []string, latestInterim string) string {
	res := concatTexts(finalTexts)
	if res == "" {
		// 某些场景终稿帧文本为空（如短句），用最后一条带标点的中间结果兜底
		return latestInterim
	}
	return res
}

func (c *Client) Results() <-chan ASRResult {
	return c.resultCh
}

func concatTexts(texts []string) string {
	seen := make(map[string]bool, len(texts))
	result := make([]string, 0, len(texts))
	for _, t := range texts {
		if t != "" && !seen[t] {
			seen[t] = true
			result = append(result, t)
		}
	}
	return strings.Join(result, "\n")
}

func (c *Client) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		c.mu.Lock()
		conn, ch := c.detachLocked()
		c.mu.Unlock()
		closeConnPair(conn, ch)
	})
}
