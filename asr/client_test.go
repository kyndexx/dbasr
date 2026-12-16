package asr

import "testing"

func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func appendString(dst []byte, field int, v string) []byte {
	dst = appendVarint(dst, uint64(field<<3|2))
	dst = appendVarint(dst, uint64(len(v)))
	return append(dst, v...)
}

// buildResultFrame 构造最小 SAMI 响应帧：field 4 为事件名，field 6 为 JSON 负载。
func buildResultFrame(event, payload string) []byte {
	var raw []byte
	raw = appendString(raw, 4, event)
	raw = appendString(raw, 6, payload)
	return raw
}

func recvOne(t *testing.T, c *Client) ASRResult {
	t.Helper()
	select {
	case r := <-c.Results():
		return r
	default:
		t.Fatalf("expected a result in Results() channel, got none")
		return ASRResult{}
	}
}

func assertNoMore(t *testing.T, c *Client) {
	t.Helper()
	select {
	case r := <-c.Results():
		t.Fatalf("unexpected extra result: %+v", r)
	default:
	}
}

func TestHandleMessageOptimizedResults(t *testing.T) {
	cases := []struct {
		name          string
		payload       string
		wantType      ResponseType
		wantText      string
		wantIsFinal   bool
		wantOptimized bool
	}{
		{
			name:          "streaming interim ignores previous nonstream track",
			payload:       `{"results":[{"text":"This is.","is_interim":true},{"text":"Previous.","is_interim":true,"extra":{"nonstream_result":true}}]}`,
			wantType:      RespInterimResult,
			wantText:      "This is.",
			wantIsFinal:   false,
			wantOptimized: false,
		},
		{
			name:          "nonstream optimized interim",
			payload:       `{"results":[{"text":"Hello World.","is_interim":true,"extra":{"nonstream_result":true,"seq_id":3}}]}`,
			wantType:      RespInterimResult,
			wantText:      "Hello World.",
			wantIsFinal:   false,
			wantOptimized: true,
		},
		{
			name:          "nonstream optimized with duplicate tracks emits once from results[0]",
			payload:       `{"results":[{"text":"Hello World.","is_interim":true,"extra":{"nonstream_result":true}},{"text":"Hello World.","is_interim":true,"extra":{"nonstream_result":true}}]}`,
			wantType:      RespInterimResult,
			wantText:      "Hello World.",
			wantIsFinal:   false,
			wantOptimized: true,
		},
		{
			name:          "VAD final",
			payload:       `{"results":[{"text":"Final VAD.","is_interim":false,"is_vad_finished":true}]}`,
			wantType:      RespFinalResult,
			wantText:      "Final VAD.",
			wantIsFinal:   true,
			wantOptimized: true,
		},
		{
			name:          "legacy final without is_vad_finished",
			payload:       `{"results":[{"text":"Legacy final.","is_interim":false}]}`,
			wantType:      RespFinalResult,
			wantText:      "Legacy final.",
			wantIsFinal:   true,
			wantOptimized: true,
		},
		{
			name:          "not interim but VAD explicitly unfinished and not nonstream",
			payload:       `{"results":[{"text":"Odd interim.","is_interim":false,"is_vad_finished":false}]}`,
			wantType:      RespInterimResult,
			wantText:      "Odd interim.",
			wantIsFinal:   false,
			wantOptimized: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := NewClient(DefaultConfig())
			defer client.Close()

			client.handleMessage(0, buildResultFrame("Result", tc.payload))

			r := recvOne(t, client)
			if r.Type != tc.wantType {
				t.Errorf("Type = %v, want %v", r.Type, tc.wantType)
			}
			if r.Text != tc.wantText {
				t.Errorf("Text = %q, want %q", r.Text, tc.wantText)
			}
			if r.IsFinal != tc.wantIsFinal {
				t.Errorf("IsFinal = %v, want %v", r.IsFinal, tc.wantIsFinal)
			}
			if r.Optimized != tc.wantOptimized {
				t.Errorf("Optimized = %v, want %v", r.Optimized, tc.wantOptimized)
			}
			assertNoMore(t, client)
		})
	}
}
