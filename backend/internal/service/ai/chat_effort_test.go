package ai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service"
)

// TestChatProviderEffortSerialization covers the personal/household Q&A
// provider factory: every selected level is serialized with the protocol's
// exact pairing, its output cap, and Model default omits the depth fields.
func TestChatProviderEffortSerialization(t *testing.T) {
	const claudeSSE = "event: message_start\n" +
		`data: {"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":1,"output_tokens":0}}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}` + "\n\n" +
		"event: message_delta\n" +
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":1,"output_tokens":1}}` + "\n\n" +
		"event: message_stop\n" +
		`data: {"type":"message_stop"}` + "\n\n"
	for _, tc := range []struct {
		name, provider, model, effort string
		check                         func(*testing.T, map[string]any)
	}{
		{
			name: "openai xhigh", provider: "openai", model: "gpt-6.2-sol", effort: "xhigh",
			check: func(t *testing.T, body map[string]any) {
				if body["reasoning_effort"] != "xhigh" || body["max_completion_tokens"] != float64(32768) || body["model"] != "gpt-6.2-sol" {
					t.Fatalf("body = %#v", body)
				}
			},
		},
		{
			name: "openai default omits depth", provider: "openai", model: "gpt-6.2-sol",
			check: func(t *testing.T, body map[string]any) {
				for _, key := range []string{"reasoning_effort", "max_completion_tokens", "max_tokens"} {
					if _, ok := body[key]; ok {
						t.Errorf("unexpected %s = %v", key, body[key])
					}
				}
			},
		},
		{
			name: "claude max", provider: "claude", model: "claude-haiku-5-5", effort: "max",
			check: func(t *testing.T, body map[string]any) {
				if body["max_tokens"] != float64(65536) {
					t.Fatalf("max_tokens = %v", body["max_tokens"])
				}
				thinking, _ := body["thinking"].(map[string]any)
				output, _ := body["output_config"].(map[string]any)
				if thinking["type"] != "adaptive" || output["effort"] != "max" {
					t.Fatalf("thinking=%v output_config=%v", body["thinking"], body["output_config"])
				}
			},
		},
		{
			name: "claude none", provider: "claude", model: "claude-haiku-5-5", effort: "none",
			check: func(t *testing.T, body map[string]any) {
				if body["max_tokens"] != float64(2048) {
					t.Fatalf("max_tokens = %v", body["max_tokens"])
				}
				thinking, _ := body["thinking"].(map[string]any)
				output, _ := body["output_config"].(map[string]any)
				if thinking["type"] != "disabled" || output["effort"] != "low" {
					t.Fatalf("thinking=%v output_config=%v", body["thinking"], body["output_config"])
				}
			},
		},
		{
			name: "claude default omits depth", provider: "claude", model: "claude-haiku-5-5",
			check: func(t *testing.T, body map[string]any) {
				if body["max_tokens"] != float64(defaultMaxTokens) {
					t.Fatalf("max_tokens = %v", body["max_tokens"])
				}
				for _, key := range []string{"thinking", "output_config"} {
					if _, ok := body[key]; ok {
						t.Errorf("unexpected %s = %v", key, body[key])
					}
				}
			},
		},
		{
			name: "ollama named", provider: "ollama", model: "gpt-oss", effort: "high",
			check: func(t *testing.T, body map[string]any) {
				if body["think"] != "high" {
					t.Fatalf("think = %#v", body["think"])
				}
				opts, _ := body["options"].(map[string]any)
				if opts["num_predict"] != float64(16384) {
					t.Fatalf("options = %#v", opts)
				}
			},
		},
		{
			name: "ollama boolean on", provider: "ollama", model: "qwen3", effort: "bool:true",
			check: func(t *testing.T, body map[string]any) {
				if got, ok := body["think"].(bool); !ok || !got {
					t.Fatalf("think = %#v, want true bool", body["think"])
				}
				opts, _ := body["options"].(map[string]any)
				if opts["num_predict"] != float64(65536) {
					t.Fatalf("options = %#v", opts)
				}
			},
		},
		{
			name: "ollama boolean off", provider: "ollama", model: "qwen3", effort: "bool:false",
			check: func(t *testing.T, body map[string]any) {
				if got, ok := body["think"].(bool); !ok || got {
					t.Fatalf("think = %#v, want false bool", body["think"])
				}
				opts, _ := body["options"].(map[string]any)
				if opts["num_predict"] != float64(2048) {
					t.Fatalf("options = %#v", opts)
				}
			},
		},
		{
			name: "ollama default omits depth", provider: "ollama", model: "qwen3",
			check: func(t *testing.T, body map[string]any) {
				for _, key := range []string{"think", "options"} {
					if _, ok := body[key]; ok {
						t.Errorf("unexpected %s = %v", key, body[key])
					}
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Error(err)
				}
				switch tc.provider {
				case "claude":
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte(claudeSSE))
				case "openai":
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n"))
				default:
					w.Header().Set("Content-Type", "application/x-ndjson")
					_, _ = w.Write([]byte("{\"message\":{\"role\":\"assistant\",\"content\":\"ok\"},\"done\":false}\n{\"message\":{\"role\":\"assistant\",\"content\":\"\"},\"done\":true,\"done_reason\":\"stop\",\"prompt_eval_count\":1,\"eval_count\":1}\n"))
				}
			}))
			defer srv.Close()
			p, err := NewChatProvider(&service.ResolvedProvider{
				Provider: tc.provider, Model: tc.model, Effort: tc.effort, Endpoint: srv.URL, Token: "fixture",
			})
			if err != nil {
				t.Fatal(err)
			}
			req := Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}
			applySelectedTarget(&req, p)
			ch, err := p.Stream(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			for d := range ch {
				if d.Err != nil {
					t.Fatalf("stream error: %v", d.Err)
				}
			}
			if len(body) == 0 {
				t.Fatal("provider request body was not captured")
			}
			tc.check(t, body)
		})
	}
}
