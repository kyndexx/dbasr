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
		wantTail      string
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
			if r.StreamingTail != tc.wantTail {
				t.Errorf("StreamingTail = %q, want %q", r.StreamingTail, tc.wantTail)
			}
			assertNoMore(t, client)
		})
	}
}

func TestHandleMessageSplitStreamingTail(t *testing.T) {
	cases := []struct {
		name          string
		payload       string
		wantType      ResponseType
		wantText      string
		wantIsFinal   bool
		wantOptimized bool
		wantTail      string
	}{
		{
			name: "EN optimized frame strips raw streaming tail",
			payload: `{"results":[` +
				`{"text":"You can learn from their own experience an issue.","is_interim":true,"extra":{"nonstream_result":true}},` +
				`{"text":"You can learn from their own","is_interim":true,"stream_asr_finish":true,"end_time":24.442,"extra":{"nonstream_result":true}},` +
				`{"text":"experience an issue","is_interim":true,"stream_asr_finish":false,"start_time":24.442,"end_time":25.422022}` +
				`]}`,
			wantType:      RespInterimResult,
			wantText:      "You can learn from their own",
			wantOptimized: true,
			wantTail:      "experience an issue.",
		},
		{
			name: "ZH optimized frame strips raw streaming tail",
			payload: `{"results":[` +
				`{"text":"感谢大家的支持，大家最好","is_interim":true,"extra":{"nonstream_result":true}},` +
				`{"text":"感谢大家的支持，大家","is_interim":true,"stream_asr_finish":true,"end_time":24.312,"extra":{"nonstream_result":true}},` +
				`{"text":"最好","is_interim":true,"stream_asr_finish":false,"start_time":24.312}` +
				`]}`,
			wantType:      RespInterimResult,
			wantText:      "感谢大家的支持，大家",
			wantOptimized: true,
			wantTail:      "最好",
		},
		{
			name: "These tail split at byte start keeps stable punctuation",
			payload: `{"results":[` +
				`{"text":"The camera can capture images around the world. These.","is_interim":true,"extra":{"nonstream_result":true}},` +
				`{"text":"The camera can capture images around the world.","is_interim":true,"stream_asr_finish":true,"end_time":15.932,"extra":{"nonstream_result":true}},` +
				`{"text":"these","is_interim":true,"stream_asr_finish":false,"start_time":15.932,"end_time":16.362001}` +
				`]}`,
			wantType:      RespInterimResult,
			wantText:      "The camera can capture images around the world.",
			wantOptimized: true,
			wantTail:      "These.",
		},
		{
			name: "mismatch raw tail leaves text unchanged",
			payload: `{"results":[` +
				`{"text":"Hello world. Goodbye.","is_interim":true,"extra":{"nonstream_result":true}},` +
				`{"text":"Hello world.","is_interim":true,"stream_asr_finish":true,"end_time":15.932,"extra":{"nonstream_result":true}},` +
				`{"text":"Something else","is_interim":true,"stream_asr_finish":false,"start_time":15.932}` +
				`]}`,
			wantType:      RespInterimResult,
			wantText:      "Hello world. Goodbye.",
			wantOptimized: true,
			wantTail:      "",
		},
		{
			name: "old format without stream_asr_finish keeps text unchanged",
			payload: `{"results":[` +
				`{"text":"Hello World.","is_interim":true,"extra":{"nonstream_result":true}},` +
				`{"text":"World.","is_interim":true,"start_time":12.0}` +
				`]}`,
			wantType:      RespInterimResult,
			wantText:      "Hello World.",
			wantOptimized: true,
			wantTail:      "",
		},
		{
			name: "final VAD frame never splits fake raw tail",
			payload: `{"results":[` +
				`{"text":"Final text. These.","is_interim":false,"is_vad_finished":true,"extra":{"nonstream_result":true}},` +
				`{"text":"Final text.","is_interim":false,"is_vad_finished":true,"stream_asr_finish":true,"end_time":20.0,"extra":{"nonstream_result":true}},` +
				`{"text":"These.","is_interim":true,"stream_asr_finish":false,"start_time":20.0}` +
				`]}`,
			wantType:      RespFinalResult,
			wantText:      "Final text. These.",
			wantIsFinal:   true,
			wantOptimized: true,
			wantTail:      "",
		},
		{
			name: "plain streaming interim keeps full cumulative text",
			payload: `{"results":[` +
				`{"text":"Hello world. Next","is_interim":true},` +
				`{"text":"Next","is_interim":true,"stream_asr_finish":false,"start_time":1.0}` +
				`]}`,
			wantType:      RespInterimResult,
			wantText:      "Hello world. Next",
			wantOptimized: false,
			wantTail:      "",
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
			if r.StreamingTail != tc.wantTail {
				t.Errorf("StreamingTail = %q, want %q", r.StreamingTail, tc.wantTail)
			}
			assertNoMore(t, client)
		})
	}
}

func TestSplitStreamingTailSafetyChecks(t *testing.T) {
	if clean, tail, ok := splitStreamingTail("around the world. These.", "these"); !ok || clean != "around the world." || tail != "These." {
		t.Fatalf("split = (%q,%q,%v), want trimmed stable and tail", clean, tail, ok)
	}
	if _, _, ok := splitStreamingTail("These.", "these"); ok {
		t.Fatal("whole-text tail must not split into empty stable text")
	}
	if _, _, ok := splitStreamingTail("Hello world.", "different"); ok {
		t.Fatal("mismatched raw tail must not split")
	}
}
