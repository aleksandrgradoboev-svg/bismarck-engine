package providers

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// Cases of pi's openai-completions-reasoning-opaque.test.ts, -reasoning.test.ts,
// -reasoning-details.test.ts and -raw-stop-reason.test.ts.

func sseChoices(choices ...string) string {
	var b strings.Builder
	for _, c := range choices {
		b.WriteString(`data: {"id":"gen-1","choices":[` + c + "]}\n\n")
	}
	return b.String()
}

func deltas(finish string, deltas ...string) string {
	choices := make([]string, 0, len(deltas)+1)
	for _, d := range deltas {
		choices = append(choices, `{"index":0,"delta":`+d+`,"finish_reason":null}`)
	}
	if finish != "" {
		choices = append(choices, `{"index":0,"delta":{},"finish_reason":"`+finish+`"}`)
	}
	return sseChoices(choices...)
}

const readCallDelta = `{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{}"}}]}`

func TestOpenAIReasoningOpaqueReplay(t *testing.T) {
	const detail = `{"type":"reasoning.encrypted","id":"call_1","data":"encrypted"}`
	for _, tc := range []struct {
		name, sse, signature string
		want                 map[string]string // reasoning keys of the replayed message
	}{
		{"with the text it streamed after",
			deltas("tool_calls", `{"reasoning_text":"Read"}`, `{"reasoning_text":" first."}`, `{"reasoning_opaque":"o1"}`, readCallDelta),
			`{"field":"reasoning_text","reasoning_opaque":"o1"}`,
			map[string]string{"reasoning_text": `"Read first."`, "reasoning_opaque": `"o1"`}},
		{"the latest one with the concatenated text",
			deltas("tool_calls", `{"reasoning_text":"A."}`, `{"reasoning_opaque":"o1"}`, readCallDelta, `{"reasoning_text":" B."}`, `{"reasoning_opaque":"o2"}`),
			`{"field":"reasoning_text","reasoning_opaque":"o2"}`,
			map[string]string{"reasoning_text": `"A. B."`, "reasoning_opaque": `"o2"`}},
		{"without text",
			deltas("tool_calls", `{"content":"Checking.","reasoning_opaque":"o1"}`, readCallDelta),
			`{"reasoning_opaque":"o1"}`,
			map[string]string{"reasoning_opaque": `"o1"`}},
		{"details win over it",
			deltas("tool_calls", `{"reasoning_text":"Plan.","reasoning_details":[`+detail+`]}`, `{"reasoning_opaque":"o1"}`, readCallDelta),
			`[` + detail + `]`,
			map[string]string{"reasoning_details": `[` + detail + `]`}},
		{"an empty one is ignored",
			deltas("tool_calls", `{"reasoning_text":"Plan."}`, `{"reasoning_opaque":""}`, readCallDelta),
			`reasoning_text`,
			map[string]string{"reasoning_text": `"Plan."`}},
		{"kept when the stream fails",
			deltas("", `{"reasoning_text":"Plan."}`, `{"reasoning_opaque":"o1"}`, `{"content":"x"}`),
			`{"field":"reasoning_text","reasoning_opaque":"o1"}`,
			map[string]string{"reasoning_text": `"Plan."`, "reasoning_opaque": `"o1"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			final := runOpenAIStream(t, tc.sse, nil)
			thinking, ok := final.Content[0].(ai.ThinkingContent)
			if !ok || thinking.ThinkingSignature != tc.signature {
				t.Fatalf("content[0] = %#v, want signature %s", final.Content[0], tc.signature)
			}
			msg := replayAssistant(t, replayModel(), final.Content,
				ai.ToolResultMessage{ToolCallID: "call_1", ToolName: "read", Content: ai.ContentList{ai.TextContent{Text: "ok"}}})
			for _, key := range []string{"reasoning", "reasoning_text", "reasoning_content", "reasoning_opaque", "reasoning_details"} {
				got := ""
				if v, present := msg[key]; present {
					raw, _ := json.Marshal(v)
					got = string(raw)
				}
				if got != tc.want[key] {
					t.Errorf("%s = %s, want %s", key, got, tc.want[key])
				}
			}
		})
	}
}

func TestDecodeOpaqueSignature(t *testing.T) {
	for _, field := range []string{"reasoning_text", ""} {
		gotField, opaque, ok := decodeOpaqueSignature(encodeOpaqueSignature(field, "o"))
		if !ok || gotField != field || opaque != "o" {
			t.Errorf("round trip of %q = %q, %q, %v", field, gotField, opaque, ok)
		}
	}
	for _, signature := range []string{"", "reasoning", "[]", `{"reasoning_opaque":""}`, `{"field":"content","reasoning_opaque":"o"}`,
		`{"field":null,"reasoning_opaque":"o"}`, `{"reasoning_opaque":1}`, "{not json"} {
		if _, _, ok := decodeOpaqueSignature(signature); ok {
			t.Errorf("%q decoded", signature)
		}
	}
}

// A reasoning.text delta with only a signature is Anthropic's, sent by
// OpenRouter on its own with the text null or absent (pi a9ee7a358).
func TestOpenAIReasoningDetailsSignatureOnlyDelta(t *testing.T) {
	for _, tc := range []struct{ name, details, want string }{
		{"merges into the text",
			`{"type":"reasoning.text","text":"Plan","index":0},{"type":"reasoning.text","signature":"S","index":0}`,
			`[{"type":"reasoning.text","text":"Plan","index":0,"signature":"S"}]`},
		{"null text keeps its place",
			`{"type":"reasoning.text","text":null,"signature":"S"}`,
			`[{"type":"reasoning.text","text":"","signature":"S"}]`},
		{"absent text goes last",
			`{"type":"reasoning.text","signature":"S","index":1}`,
			`[{"type":"reasoning.text","signature":"S","index":1,"text":""}]`},
		{"different indexes stay apart",
			`{"type":"reasoning.text","index":0,"text":"","signature":"S0"},{"type":"reasoning.text","index":1,"signature":"S1"}`,
			`[{"type":"reasoning.text","index":0,"text":"","signature":"S0"},{"type":"reasoning.text","index":1,"signature":"S1","text":""}]`},
		{"no signature is dropped",
			`{"type":"reasoning.summary","summary":"s"},{"type":"reasoning.text","signature":""}`,
			`[{"type":"reasoning.summary","summary":"s"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			final := runOpenAIStream(t, deltas("stop", `{"reasoning_details":[`+tc.details+`]}`), nil)
			if _, sig := thinkingSig(final); sig != tc.want {
				t.Fatalf("signature =\n%s\nwant\n%s", sig, tc.want)
			}
		})
	}
}

func TestOpenRouterNativeFinishReason(t *testing.T) {
	finish := func(reason, native string) string {
		return `{"index":0,"delta":{},"finish_reason":"` + reason + `","native_finish_reason":"` + native + `"}`
	}
	delta := func(d string) string { return `{"index":0,"delta":` + d + `,"finish_reason":null}` }
	const empty = "OpenRouter returned an empty response (native_finish_reason: "
	for _, tc := range []struct {
		name     string
		provider string
		choices  []string
		stop     ai.StopReason
		raw, err string
		retry    bool
	}{
		{"with text", "openrouter", []string{delta(`{"content":"Done."}`), finish("stop", "MALFORMED_RESPONSE")}, ai.StopStop, "stop.MALFORMED_RESPONSE", "", false},
		{"after reasoning only", "openrouter", []string{delta(`{"reasoning":"Hm."}`), finish("stop", "MALFORMED_RESPONSE")}, ai.StopError, "stop.MALFORMED_RESPONSE", empty + "MALFORMED_RESPONSE)", true},
		{"whitespace, lower case", "openrouter", []string{delta(`{"content":"  "}`), finish("stop", "malformed_response")}, ai.StopError, "stop.malformed_response", empty + "malformed_response)", true},
		{"another empty stop", "openrouter", []string{finish("stop", "SAFETY")}, ai.StopStop, "stop.SAFETY", "", false},
		{"tool call", "openrouter", []string{delta(readCallDelta), finish("tool_calls", "STOP")}, ai.StopToolUse, "tool_calls.STOP", "", false},
		{"error, repeated without it", "openrouter", []string{finish("error", "MALFORMED_FUNCTION_CALL"), `{"index":0,"delta":{},"finish_reason":"error"}`},
			ai.StopError, "error.MALFORMED_FUNCTION_CALL", "Provider finish_reason: error (native_finish_reason: MALFORMED_FUNCTION_CALL)", true},
		{"equal to finish_reason", "openrouter", []string{finish("stop", "stop")}, ai.StopStop, "stop", "", false},
		{"other provider", "openai", []string{finish("stop", "MALFORMED_RESPONSE")}, ai.StopStop, "stop", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			final := runOpenAIStream(t, sseChoices(tc.choices...), func(m *ai.Model) { m.Provider = tc.provider })
			if final.StopReason != tc.stop || final.RawStopReason != tc.raw || final.ErrorMessage != tc.err {
				t.Fatalf("got %s / %s / %q", final.StopReason, final.RawStopReason, final.ErrorMessage)
			}
			if got := ai.IsRetryableAssistantError(*final); got != tc.retry {
				t.Fatalf("retryable = %v", got)
			}
		})
	}
}

// GitHub Copilot reports reasoning tokens at the top level of usage (pi
// 86918f9ee).
func TestOpenAIUsageTopLevelReasoningTokens(t *testing.T) {
	for usage, want := range map[string]int{
		`{"reasoning_tokens":7}`: 7,
		`{"reasoning_tokens":7,"completion_tokens_details":{"reasoning_tokens":3}}`: 3,
		`{"reasoning_tokens":7,"completion_tokens_details":{"reasoning_tokens":0}}`: 7,
		`{}`: 0,
	} {
		final := runOpenAIStream(t, `data: {"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}],"usage":`+usage+"}\n\n", nil)
		if final.Usage.Reasoning != want {
			t.Errorf("%s: reasoning = %v, want %d", usage, final.Usage.Reasoning, want)
		}
	}
}
