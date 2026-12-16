package sami

import (
	"strings"
	"testing"
)

func buildTestResponse(payload string) []byte {
	var b []byte
	b = appendString(b, 1, "req-123")
	b = appendString(b, 2, "task-0123456789abcdef0123456789")
	b = appendString(b, 3, "ASR")
	b = appendString(b, 4, "Result")
	b = appendVarintField(b, 5, 200)
	b = appendString(b, 6, payload)
	b = appendString(b, 8, "req-456")
	b = appendVarintField(b, 9, 3)
	return b
}

func TestDecodeResponseParityWithDecode(t *testing.T) {
	payload := `{"results":[{"text":"你好世界","is_interim":false,"is_vad_finished":true}],"extra":{"packet_number":7}}`
	raw := buildTestResponse(payload)

	frame, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(frame.Fields) == 0 {
		t.Fatal("Decode returned no raw fields")
	}
	resp, err := DecodeResponse(raw)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if resp.Event != frame.Event || resp.StatusText != frame.StatusText ||
		resp.PayloadJSON != frame.PayloadJSON || resp.RequestID != frame.RequestID ||
		resp.TaskID != frame.TaskID {
		t.Fatalf("mismatch:\n resp=%+v\nframe=%+v", resp, frame)
	}
	if resp.Event != "Result" || resp.PayloadJSON != payload || resp.StatusCode != 200 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.RequestID != "req-456" || resp.TaskID != "task-0123456789abcdef0123456789" {
		t.Fatalf("unexpected ids: %+v", resp)
	}

	// 返回的字符串不能引用输入切片，避免调用方复用缓冲区时被改写。
	for i := range raw {
		raw[i] = 'x'
	}
	if resp.PayloadJSON != payload || resp.Event != "Result" {
		t.Fatalf("response aliases input buffer: %+v", resp)
	}
}

func TestDecodeResponseStatusTextAndBinaryField(t *testing.T) {
	var raw []byte
	raw = appendString(raw, 4, "TaskFailed")
	raw = appendBytes(raw, 5, []byte{0xff, 0xfe, 0x00, 0x01, 0x02}) // 非法 UTF-8，不应被当成事件
	raw = appendString(raw, 6, "upstream timeout")
	raw = appendBytes(raw, 7, []byte{0xff, 0xfe, 0xfd, 0xfc, 0x01, 0x02, 0x03}) // 音频/二进制字段应跳过

	resp, err := DecodeResponse(raw)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	if resp.Event != "TaskFailed" || resp.StatusText != "upstream timeout" || resp.PayloadJSON != "" {
		t.Fatalf("unexpected response: %+v", resp)
	}

	var payloadInField7 []byte
	payloadInField7 = appendString(payloadInField7, 7, `{"results":[{"text":"from7"}]}`)
	resp7, err := DecodeResponse(payloadInField7)
	if err != nil {
		t.Fatalf("DecodeResponse field 7: %v", err)
	}
	if resp7.PayloadJSON != `{"results":[{"text":"from7"}]}` {
		t.Fatalf("field 7 payload = %q", resp7.PayloadJSON)
	}
}

func TestDecodeResponseErrors(t *testing.T) {
	tests := []struct {
		name string
		raw  []byte
		want string
	}{
		{"bad key varint", []byte{0x80}, "bad key varint"},
		{"bad varint value", []byte{0x08, 0x80}, "bad varint value"},
		{"bad length varint", []byte{0x0a, 0x80}, "bad length varint"},
		{"length overflow", []byte{0x0a, 0x05, 0x01}, "exceeds remaining"},
		{"truncated fixed64", []byte{0x09, 0x01, 0x02}, "truncated fixed64"},
		{"truncated fixed32", []byte{0x0d, 0x01}, "truncated fixed32"},
		{"unsupported wire type", []byte{0x0b}, "unsupported wire type"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeResponse(tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
}

var (
	benchmarkFrame    *Frame
	benchmarkResponse *Response
)

func benchmarkResponseFrame() []byte {
	return buildTestResponse(`{"results":[{"text":"请帮我把这段话转成文字，谢谢。","is_interim":false,"is_vad_finished":true}],"extra":{"packet_number":7}}`)
}

func BenchmarkDecode(b *testing.B) {
	raw := benchmarkResponseFrame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f, err := Decode(raw)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkFrame = f
	}
}

func BenchmarkDecodeResponse(b *testing.B) {
	raw := benchmarkResponseFrame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, err := DecodeResponse(raw)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkResponse = r
	}
}

func benchmarkResponseFrameWithBinary() []byte {
	raw := buildTestResponse(`{"results":[{"text":"测试"}]}`)
	raw = appendBytes(raw, 7, make([]byte, 2048))
	return raw
}

func BenchmarkDecodeWithBinaryField(b *testing.B) {
	raw := benchmarkResponseFrameWithBinary()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f, err := Decode(raw)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkFrame = f
	}
}

func BenchmarkDecodeResponseWithBinaryField(b *testing.B) {
	raw := benchmarkResponseFrameWithBinary()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, err := DecodeResponse(raw)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkResponse = r
	}
}
