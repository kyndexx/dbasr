// Package sami implements the SAMI protobuf-like wire format used by DoubaoIME ASR.
//
// Field mapping (AsrRequest):
//
//	2: token/appKey (string)
//	3: service_name (string, always "ASR")
//	5: method_name (string: StartTask/StartSession/FinishSession/TaskRequest)
//	6: payload (string JSON)
//	7: audio_data (bytes, Opus-encoded)
//	8: request_id (string UUID)
//	9: frame_state (varint enum: 1=FIRST, 3=MIDDLE, 9=LAST)
//
// Field mapping (AsrResponse):
//
//	1: request_id (string)
//	2: task_id (string)
//	3: service_name (string)
//	4: message_type (string: TaskStarted, SessionStarted, etc.)
//	5: status_code (varint)
//	6: status_message (string)
//	7: result_json (string JSON)
//	9: unknown (varint)
package sami

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"
)

type WireType uint64

const (
	WireVarint  WireType = 0
	WireFixed64 WireType = 1
	WireBytes   WireType = 2
	WireFixed32 WireType = 5
)

const (
	FrameStateUnspecified = 0
	FrameStateFirst       = 1
	FrameStateMiddle      = 3
	FrameStateLast        = 9
)

type RawField struct {
	Number int      `json:"number"`
	Wire   WireType `json:"wire"`
	Varint uint64   `json:"varint,omitempty"`
	Bytes  []byte   `json:"-"`
	Text   string   `json:"text,omitempty"`
	Hex    string   `json:"hex,omitempty"`
	Len    int      `json:"len,omitempty"`
}

type Frame struct {
	RequestID   string     `json:"request_id,omitempty"`
	TaskID      string     `json:"task_id,omitempty"`
	AppKey      string     `json:"app_key,omitempty"`
	Service     string     `json:"service,omitempty"`
	Event       string     `json:"event,omitempty"`
	StatusCode  uint64     `json:"status_code,omitempty"`
	StatusText  string     `json:"status_text,omitempty"`
	PayloadJSON string     `json:"payload_json,omitempty"`
	AudioLen    int        `json:"audio_len,omitempty"`
	AudioPrefix string     `json:"audio_prefix,omitempty"`
	FrameState  uint64     `json:"frame_state,omitempty"`
	Fields      []RawField `json:"fields"`
}

// Response 是服务端响应的轻量视图：只保留事件、状态和结果 JSON，
// 不构建 RawField 列表，也不复制音频等无关字段。
type Response struct {
	RequestID   string `json:"request_id,omitempty"`
	TaskID      string `json:"task_id,omitempty"`
	Event       string `json:"event,omitempty"`
	StatusCode  uint64 `json:"status_code,omitempty"`
	StatusText  string `json:"status_text,omitempty"`
	PayloadJSON string `json:"payload_json,omitempty"`
}

func EncodeStartTask(appKey, requestID string) []byte {
	var b []byte
	b = appendBytes(b, 2, []byte(appKey))
	b = appendBytes(b, 3, []byte("ASR"))
	b = appendBytes(b, 5, []byte("StartTask"))
	b = appendBytes(b, 8, []byte(requestID))
	return b
}

func EncodeStartSession(appKey, requestID string, sessionJSON []byte) []byte {
	var b []byte
	b = appendBytes(b, 2, []byte(appKey))
	b = appendBytes(b, 3, []byte("ASR"))
	b = appendBytes(b, 5, []byte("StartSession"))
	b = appendBytes(b, 6, sessionJSON)
	b = appendBytes(b, 8, []byte(requestID))
	return b
}

func EncodeTaskRequest(requestID string, timestampMS int64, frameState int, audioData []byte) []byte {
	var metaBuf [64]byte
	meta := append(metaBuf[:0], `{"extra":{},"timestamp_ms":`...)
	meta = strconv.AppendInt(meta, timestampMS, 10)
	meta = append(meta, '}')

	b := make([]byte, 0, len(audioData)+160)
	b = appendString(b, 3, "ASR")
	b = appendString(b, 5, "TaskRequest")
	b = appendBytes(b, 6, meta)
	b = appendBytes(b, 7, audioData)
	b = appendString(b, 8, requestID)
	b = appendVarintField(b, 9, uint64(frameState))
	return b
}

func EncodeFinishSession(appKey, requestID string) []byte {
	var b []byte
	b = appendBytes(b, 2, []byte(appKey))
	b = appendBytes(b, 3, []byte("ASR"))
	b = appendBytes(b, 5, []byte("FinishSession"))
	b = appendBytes(b, 8, []byte(requestID))
	return b
}

func Decode(data []byte) (*Frame, error) {
	fields, err := decodeRaw(data)
	if err != nil {
		return nil, err
	}
	f := &Frame{Fields: fields}
	for _, rf := range fields {
		s := rf.Text
		switch rf.Number {
		case 1:
			if s != "" {
				f.RequestID = s
			}
		case 2:
			if s != "" {
				if len(rf.Bytes) < 20 {
					f.AppKey = s
				} else {
					f.TaskID = s
				}
			}
		case 3:
			if s != "" {
				f.Service = s
			}
		case 4:
			if s != "" {
				f.Event = s
			}
		case 5:
			if s != "" {
				f.Event = s
			}
		case 6:
			if looksJSON(s) {
				f.PayloadJSON = s
			} else if s != "" {
				f.StatusText = s
			}
		case 7:
			if looksJSON(s) {
				f.PayloadJSON = s
			} else {
				f.AudioLen = len(rf.Bytes)
				if len(rf.Bytes) > 0 {
					f.AudioPrefix = hexPrefix(rf.Bytes, 16)
				}
			}
		case 8:
			if s != "" {
				f.RequestID = s
			}
		case 9:
			if rf.Wire == WireVarint {
				f.FrameState = rf.Varint
			}
		}
	}
	return f, nil
}

// DecodeResponse 解析服务端响应帧，语义与 Decode 对响应字段的处理保持一致，
// 但跳过原始字段列表构建和所有无关/二进制字段的复制。
func DecodeResponse(raw []byte) (*Response, error) {
	r := &Response{}
	for i := 0; i < len(raw); {
		key, n, ok := readVarint(raw[i:])
		if !ok {
			return nil, errors.New("bad key varint")
		}
		i += n
		num := int(key >> 3)
		wt := WireType(key & 7)
		switch wt {
		case WireVarint:
			v, n, ok := readVarint(raw[i:])
			if !ok {
				return nil, errors.New("bad varint value")
			}
			i += n
			if num == 5 {
				r.StatusCode = v
			}
		case WireBytes:
			ln, n, ok := readVarint(raw[i:])
			if !ok {
				return nil, errors.New("bad length varint")
			}
			i += n
			if ln > uint64(len(raw)-i) {
				return nil, fmt.Errorf("length %d exceeds remaining %d", ln, len(raw)-i)
			}
			b := raw[i : i+int(ln)]
			i += int(ln)
			switch num {
			case 1:
				if len(b) > 0 && isUTF8Text(b) {
					r.RequestID = string(b)
				}
			case 2:
				// 兼容 Decode 的启发式：短字段视为 app_key，不作为 task_id。
				if len(b) >= 20 && isUTF8Text(b) {
					r.TaskID = string(b)
				}
			case 4:
				if len(b) > 0 && isUTF8Text(b) {
					r.Event = string(b)
				}
			case 5:
				if len(b) > 0 && isUTF8Text(b) {
					r.Event = string(b)
				}
			case 6:
				if len(b) > 0 && isUTF8Text(b) {
					if looksJSONBytes(b) {
						r.PayloadJSON = string(b)
					} else {
						r.StatusText = string(b)
					}
				}
			case 7:
				if len(b) > 0 && isUTF8Text(b) && looksJSONBytes(b) {
					r.PayloadJSON = string(b)
				}
			case 8:
				if len(b) > 0 && isUTF8Text(b) {
					r.RequestID = string(b)
				}
			}
		case WireFixed64:
			if len(raw)-i < 8 {
				return nil, errors.New("truncated fixed64")
			}
			i += 8
		case WireFixed32:
			if len(raw)-i < 4 {
				return nil, errors.New("truncated fixed32")
			}
			i += 4
		default:
			return nil, fmt.Errorf("unsupported wire type %d at field %d", wt, num)
		}
	}
	return r, nil
}

func decodeRaw(data []byte) ([]RawField, error) {
	var out []RawField
	for i := 0; i < len(data); {
		key, n, ok := readVarint(data[i:])
		if !ok {
			return out, errors.New("bad key varint")
		}
		i += n
		num := int(key >> 3)
		wt := WireType(key & 7)
		rf := RawField{Number: num, Wire: wt}
		switch wt {
		case WireVarint:
			v, n, ok := readVarint(data[i:])
			if !ok {
				return out, errors.New("bad varint value")
			}
			i += n
			rf.Varint = v
		case WireBytes:
			ln, n, ok := readVarint(data[i:])
			if !ok {
				return out, errors.New("bad length varint")
			}
			i += n
			if ln > uint64(len(data)-i) {
				return out, fmt.Errorf("length %d exceeds remaining %d", ln, len(data)-i)
			}
			rf.Bytes = append([]byte(nil), data[i:i+int(ln)]...)
			i += int(ln)
			rf.Len = int(ln)
			if isUTF8Text(rf.Bytes) {
				rf.Text = string(rf.Bytes)
			} else {
				rf.Hex = hexPrefix(rf.Bytes, 64)
			}
		case WireFixed64:
			if len(data)-i < 8 {
				return out, errors.New("truncated fixed64")
			}
			rf.Bytes = append([]byte(nil), data[i:i+8]...)
			rf.Hex = hex.EncodeToString(rf.Bytes)
			i += 8
		case WireFixed32:
			if len(data)-i < 4 {
				return out, errors.New("truncated fixed32")
			}
			rf.Bytes = append([]byte(nil), data[i:i+4]...)
			rf.Hex = hex.EncodeToString(rf.Bytes)
			i += 4
		default:
			return out, fmt.Errorf("unsupported wire type %d at field %d", wt, num)
		}
		out = append(out, rf)
	}
	return out, nil
}

func appendBytes(dst []byte, field int, v []byte) []byte {
	dst = appendVarint(dst, uint64(field<<3|int(WireBytes)))
	dst = appendVarint(dst, uint64(len(v)))
	return append(dst, v...)
}

func appendString(dst []byte, field int, v string) []byte {
	dst = appendVarint(dst, uint64(field<<3|int(WireBytes)))
	dst = appendVarint(dst, uint64(len(v)))
	return append(dst, v...)
}

func appendVarintField(dst []byte, field int, v uint64) []byte {
	dst = appendVarint(dst, uint64(field<<3|int(WireVarint)))
	return appendVarint(dst, v)
}

func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func readVarint(b []byte) (uint64, int, bool) {
	var x uint64
	for s, i := uint(0), 0; i < len(b) && i < 10; i, s = i+1, s+7 {
		c := b[i]
		if c < 0x80 {
			return x | uint64(c)<<s, i + 1, true
		}
		x |= uint64(c&0x7f) << s
	}
	return 0, 0, false
}

func looksJSON(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c == ' ' || c == '\n' || c == '\t' || c == '\r' {
			continue
		}
		return c == '{' || c == '['
	}
	return false
}

func looksJSONBytes(b []byte) bool {
	for _, c := range b {
		if c == ' ' || c == '\n' || c == '\t' || c == '\r' {
			continue
		}
		return c == '{' || c == '['
	}
	return false
}

func isUTF8Text(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, c := range b {
		if c < 0x20 && c != '\n' && c != '\r' && c != '\t' {
			return false
		}
	}
	return true
}

func hexPrefix(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return hex.EncodeToString(b)
}
