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
	"time"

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
	Error   string
}

// ErrSendQueueFull 表示音频发送队列已满（网络写入阻塞时用于丢弃最新音频帧）。
var ErrSendQueueFull = errors.New("send queue full")

type Client struct {
	cfg       *Config
	mu        sync.Mutex
	connectMu sync.Mutex
	conn      *websocket.Conn
	writeCh   chan []byte
	taskID    string
	used      bool // 当前连接是否已经发起过 Task（同一连接不能重复 StartTask）
	resultCh  chan ASRResult
	closeOnce sync.Once
	done      chan struct{}
}

func NewClient(cfg *Config) *Client {
	return &Client{
		cfg:      cfg,
		resultCh: make(chan ASRResult, 256),
		done:     make(chan struct{}),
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

func (c *Client) resetConnection() {
	c.mu.Lock()
	old := c.conn
	oldCh := c.writeCh
	c.conn = nil
	c.writeCh = nil
	c.taskID = ""
	c.used = false
	c.mu.Unlock()
	if old != nil {
		old.Close()
	}
	if oldCh != nil {
		close(oldCh)
	}
}

func (c *Client) EnsureConnected(ctx context.Context) error {
	c.mu.Lock()
	if c.conn != nil {
		c.mu.Unlock()
		return nil // already connected
	}
	c.mu.Unlock()
	return c.Connect(ctx)
}

func (c *Client) Connect(ctx context.Context) error {
	c.connectMu.Lock()
	defer c.connectMu.Unlock()

	// 新会话使用全新的 WebSocket 连接，避免旧连接上的 Task 状态残留
	c.resetConnection()

	wsURL := c.cfg.WsURL()
	log.Printf("[CONNECT] %s", wsURL)

	dialer := &websocket.Dialer{
		HandshakeTimeout: time.Duration(c.cfg.ConnectTimeout) * time.Second,
		TLSClientConfig: &tls.Config{
			ClientSessionCache: tls.NewLRUClientSessionCache(8),
		},
	}

	hdrs := c.cfg.Headers()
	httpHeader := http.Header{}
	for k, v := range hdrs {
		httpHeader.Set(k, v)
	}

	conn, _, err := dialer.DialContext(ctx, wsURL, httpHeader)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}

	writeCh := make(chan []byte, 256)
	c.mu.Lock()
	c.conn = conn
	c.writeCh = writeCh
	c.used = false
	c.mu.Unlock()

	go c.readLoop(conn)
	go c.writeLoop(conn, writeCh)
	return nil
}

func (c *Client) readLoop(conn *websocket.Conn) {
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
			if c.conn != conn {
				c.mu.Unlock()
				return
			}
			c.conn = nil
			c.used = false
			writeCh := c.writeCh
			c.writeCh = nil
			c.mu.Unlock()
			conn.Close()
			if writeCh != nil {
				close(writeCh)
			}
			log.Printf("[CONN] Connection lost: %v", err)
			c.pushResult(ASRResult{Type: RespError, Error: fmt.Sprintf("connection lost: %v", err)})
			return
		}
		c.mu.Lock()
		current := c.conn == conn
		c.mu.Unlock()
		if !current {
			return
		}
		c.handleMessage(msg)
	}
}

func (c *Client) writeLoop(conn *websocket.Conn, ch <-chan []byte) {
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
				current := c.conn == conn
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
	select {
	case c.resultCh <- r:
		return
	default:
	}
	// 中间结果可以丢弃（只保留最新即可），控制事件和终稿不能静默丢弃
	if r.Type == RespInterimResult {
		return
	}
	select {
	case c.resultCh <- r:
	case <-c.done:
	}
}

func (c *Client) handleMessage(raw []byte) {
	fr, err := sami.Decode(raw)
	if err != nil {
		log.Printf("[DECODE ERROR] %v", err)
		return
	}

	switch fr.Event {
	case "TaskStarted":
		log.Printf("[TASK] Started: task=%s", fr.RequestID)
		c.pushResult(ASRResult{Type: RespTaskStarted})

	case "SessionStarted":
		log.Printf("[SESSION] Started")
		c.pushResult(ASRResult{Type: RespSessionStarted})

	case "SessionFinished":
		log.Printf("[SESSION] Finished")
		c.pushResult(ASRResult{Type: RespSessionFinished})

	case "TaskFailed", "SessionFailed":
		msg := fmt.Sprintf("server error: %s (%s)", fr.Event, fr.StatusText)
		log.Printf("[ERROR] %s", msg)
		c.pushResult(ASRResult{Type: RespError, Error: msg})

	default:
		if fr.PayloadJSON == "" {
			return
		}

		var resp struct {
			Results []struct {
				Text          string `json:"text"`
				IsInterim     *bool  `json:"is_interim"`
				IsVADFinished *bool  `json:"is_vad_finished"`
			} `json:"results"`
			Extra struct {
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
		if isFinal {
			log.Printf("[FINAL] %d chars", len([]rune(r.Text)))
			c.pushResult(ASRResult{Type: RespFinalResult, Text: r.Text, IsFinal: true})
		} else {
			c.pushResult(ASRResult{Type: RespInterimResult, Text: r.Text, IsFinal: false})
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

func (c *Client) waitForResult(ctx context.Context, expected ResponseType, timeout time.Duration) (ASRResult, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return ASRResult{}, ctx.Err()
		case <-timer.C:
			return ASRResult{}, fmt.Errorf("timeout waiting for %v", expected)
		case r := <-c.resultCh:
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

func (c *Client) StartSession(ctx context.Context) error {
	c.mu.Lock()
	needReconnect := c.conn == nil || c.used
	c.mu.Unlock()

	// 同一个 WebSocket 连接上重复 StartTask 会被服务端以 TaskFailed
	// (TaskAlreadyStarted) 拒绝并断开，所以每次会话都重连。
	if needReconnect {
		if err := c.Connect(ctx); err != nil {
			return err
		}
	}
	// 清掉上一轮失败/关闭残留的事件，避免被本轮 waitForResult 误消费
	c.drainResults()

	taskID := uuid()
	c.mu.Lock()
	c.taskID = taskID
	c.used = true
	c.mu.Unlock()
	log.Printf("[TASK] taskID=%s", taskID)

	if err := c.sendBinary(sami.EncodeStartTask(c.cfg.Token, taskID), 5*time.Second); err != nil {
		return fmt.Errorf("send StartTask: %w", err)
	}
	if _, err := c.waitForResult(ctx, RespTaskStarted, 10*time.Second); err != nil {
		return fmt.Errorf("StartTask: %w", err)
	}

	sessionJSON := c.cfg.SessionConfigJSON()
	if err := c.sendBinary(sami.EncodeStartSession(c.cfg.Token, taskID, []byte(sessionJSON)), 5*time.Second); err != nil {
		return fmt.Errorf("send StartSession: %w", err)
	}
	if _, err := c.waitForResult(ctx, RespSessionStarted, 10*time.Second); err != nil {
		return fmt.Errorf("StartSession: %w", err)
	}

	log.Printf("[READY] Session ready, start speaking...")
	return nil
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
	c.taskID = ""
	c.mu.Unlock()
	if taskID == "" {
		return "", fmt.Errorf("no active session")
	}

	log.Printf("[FINISH] Sending FinishSession...")
	if err := c.sendBinary(sami.EncodeFinishSession(c.cfg.Token, taskID), 5*time.Second); err != nil {
		return "", fmt.Errorf("send FinishSession: %w", err)
	}

	var finalTexts []string
	timeout := time.After(15 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return concatTexts(finalTexts), ctx.Err()
		case <-timeout:
			return concatTexts(finalTexts), nil
		case r := <-c.resultCh:
			switch r.Type {
			case RespFinalResult:
				finalTexts = append(finalTexts, r.Text)
			case RespSessionFinished:
				return concatTexts(finalTexts), nil
			case RespError:
				return concatTexts(finalTexts), fmt.Errorf("%s", r.Error)
			}
		}
	}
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
		conn := c.conn
		writeCh := c.writeCh
		c.conn = nil
		c.writeCh = nil
		c.mu.Unlock()
		if conn != nil {
			conn.Close()
		}
		if writeCh != nil {
			close(writeCh)
		}
	})
}
