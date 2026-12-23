package providers

import (
	"fmt"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// TestResponsesReasoningRemovals transliterates
// openai-responses-input-transformations.test.ts (upstream 03de604b8), but for
// its Codex case: this engine has no Codex adapter.
func TestResponsesReasoningRemovals(t *testing.T) {
	const (
		prefixMismatch       = `{"type":"reasoning","id":"rs_edited","action":"removed","reason":"prefix_mismatch"}`
		organizationMismatch = `{"type":"reasoning","id":"rs_org","action":"removed","reason":"organization_mismatch"}`
		turnBoundary         = `{"type":"reasoning","id":"rs_old_turn","action":"removed","reason":"turn_boundary"}`
		futureReason         = `{"type":"reasoning","id":"rs_future","action":"removed","reason":"future_reason"}`
	)
	run := func(t *testing.T, report, status string) *ai.AssistantMessage {
		event := "response." + status
		member := ""
		if report != "" {
			member = `,"input_transformations":` + report
		}
		if status == "incomplete" {
			member += `,"incomplete_details":{"reason":"max_output_tokens"}`
		}
		sse := fmt.Sprintf("data: {\"type\":%q,\"sequence_number\":0,\"response\":{\"id\":\"resp_transformations\",\"status\":%q,\"output\":[]%s}}\n\n", event, status, member)
		return runResponsesSSE(t, reasoningModel(), ai.Context{Messages: []ai.Message{ai.NewUserText("hi", 1)}}, sse)
	}
	for _, tc := range []struct {
		name, report, status string
		stop                 ai.StopReason
		// want is the diagnostic's details; empty for no diagnostic.
		want string
	}{
		{"removed items with their reasons", "[" + prefixMismatch + "," + turnBoundary + "," + organizationMismatch + "]", "completed", ai.StopStop,
			`{"transformations":[` + prefixMismatch + "," + organizationMismatch + `]}`},
		{"an incomplete response", "[" + prefixMismatch + "]", "incomplete", ai.StopLength, `{"transformations":[` + prefixMismatch + `]}`},
		{"a reason the SDK does not know", "[" + futureReason + "]", "completed", ai.StopStop, `{"transformations":[` + futureReason + `]}`},
		{"no report", "", "completed", ai.StopStop, ""},
		{"a null report", "null", "completed", ai.StopStop, ""},
		{"an empty report", "[]", "completed", ai.StopStop, ""},
		{"turn boundaries", "[" + turnBoundary + "," + turnBoundary + "]", "completed", ai.StopStop, ""},
		{"a malformed report", `{"malformed":true}`, "completed", ai.StopStop, ""},
		{"other items", `[null,"rs_text",{"type":"message","id":"msg_1","action":"removed","reason":"prefix_mismatch"}]`, "completed", ai.StopStop, ""},
		{"another action", `[{"type":"reasoning","id":"rs_changed","action":"changed","reason":"prefix_mismatch"}]`, "completed", ai.StopStop, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			final := run(t, tc.report, tc.status)
			if final.StopReason != tc.stop {
				t.Fatalf("stop %s %q, want %s", final.StopReason, final.ErrorMessage, tc.stop)
			}
			if tc.want == "" {
				if final.Diagnostics != nil {
					t.Fatalf("diagnostics %s, want none", mustJSON(t, final.Diagnostics))
				}
				return
			}
			if len(final.Diagnostics) != 1 || final.Diagnostics[0].Type != "openai_input_transformations" || final.Diagnostics[0].Timestamp == 0 {
				t.Fatalf("diagnostics %s", mustJSON(t, final.Diagnostics))
			}
			if got := mustJSON(t, final.Diagnostics[0].Details); got != tc.want {
				t.Fatalf("details %s\nwant    %s", got, tc.want)
			}
		})
	}
}

// TestResponsesReplaysToolCallsCompleted is openai-responses-tool-call-replay
// .test.ts (upstream 03de604b8) for the function call; the custom one is
// TestResponsesGrammarToolCallReplay.
func TestResponsesReplaysToolCallsCompleted(t *testing.T) {
	model := reasoningModel()
	in := mustResponsesInput(t, model, ai.Context{Messages: []ai.Message{
		ai.NewUserText("Use the tools.", 1),
		ai.AssistantMessage{
			Content: ai.ContentList{ai.ToolCall{ID: "call_1|fc_1", Name: "read", Arguments: map[string]any{"path": "calc.py"}}},
			Model:   model.ID, Provider: model.Provider, Api: model.Api, StopReason: ai.StopToolUse,
		},
		ai.ToolResultMessage{ToolCallID: "call_1|fc_1", ToolName: "read", Content: ai.ContentList{ai.TextContent{Text: "ok"}}},
	}})
	want := `{"arguments":"{\"path\":\"calc.py\"}","call_id":"call_1","id":"fc_1","name":"read","status":"completed","type":"function_call"}`
	if got := mustJSON(t, findResponsesItem(in, "function_call")); got != want {
		t.Fatalf("function_call %s\nwant          %s", got, want)
	}
}
