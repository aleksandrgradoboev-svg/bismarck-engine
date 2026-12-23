package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// Cases of pi's anthropic-message-threads.test.ts at bd6ea5c9.

type threadRequest struct {
	body  map[string]any
	betas []string
}

func (r threadRequest) thread() string {
	thread, _ := r.body["thread"].(map[string]any)
	if thread == nil {
		return ""
	}
	id, _ := thread["previous_message_id"].(string)
	return strings.TrimSpace(fmt.Sprint(thread["type"], " ", id))
}

type threadReply func(r threadRequest) *http.Response

// threadHarness is a fake Anthropic endpoint, reached through the client: it
// records the requests and answers from the queue, else with a plain reply
// whose id is msg_<number of the request>.
type threadHarness struct {
	t        *testing.T
	requests []threadRequest
	queue    []threadReply
	session  string
	messages []ai.Message
}

func newThreadHarness(t *testing.T) *threadHarness {
	t.Cleanup(func() { ai.CleanupSessionResources("") })
	return &threadHarness{t: t, session: t.Name()}
}

func (h *threadHarness) Do(r *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	request := threadRequest{betas: strings.Split(r.Header.Get("anthropic-beta"), ",")}
	if err := json.Unmarshal(raw, &request.body); err != nil {
		return nil, err
	}
	h.requests = append(h.requests, request)
	if len(h.queue) > 0 {
		next := h.queue[0]
		h.queue = h.queue[1:]
		return next(request), nil
	}
	return threadAnswer(fmt.Sprintf("msg_%d", len(h.requests)), "")(request), nil
}

func threadResponse(status int, contentType, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(bytes.NewBufferString(body))}
}

// threadAnswer replies with a text block after the given blocks' events; stop
// reason tool_use when they hold a tool call.
func threadAnswer(id, blocks string) threadReply {
	stop := "end_turn"
	if strings.Contains(blocks, "tool_use") {
		stop = "tool_use"
	}
	return threadStream(id, "", blocks, stop, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
}

func threadStream(id, model, blocks, stop, end string) threadReply {
	return func(r threadRequest) *http.Response {
		served := model
		if served == "" {
			served, _ = r.body["model"].(string)
		}
		return threadResponse(200, "text/event-stream",
			threadEvent(`{"type":"message_start","message":{"id":"`+id+`","model":"`+served+`","usage":{"input_tokens":10,"output_tokens":0}}}`)+
				threadEvent(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)+
				threadEvent(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"answer"}}`)+
				threadEvent(`{"type":"content_block_stop","index":0}`)+blocks+
				threadEvent(`{"type":"message_delta","delta":{"stop_reason":"`+stop+`"},"usage":{"output_tokens":1}}`)+end)
	}
}

func threadEvent(data string) string {
	var event struct{ Type string }
	_ = json.Unmarshal([]byte(data), &event)
	return "event: " + event.Type + "\ndata: " + data + "\n\n"
}

func threadToolCall(id, name string) string {
	return threadEvent(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"`+id+`","name":"`+name+`","input":{}}}`) +
		threadEvent(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"z\":1.50,\"content\":\"x\"}"}}`) +
		threadEvent(`{"type":"content_block_stop","index":1}`)
}

func threadError(status int, message, code string) threadReply {
	details := ""
	if code != "" {
		details = `,"details":{"error_code":"` + code + `"}`
	}
	return func(threadRequest) *http.Response {
		return threadResponse(status, "application/json",
			`{"type":"error","error":{"type":"invalid_request_error","message":"`+message+`"`+details+`}}`)
	}
}

type threadTurn struct {
	model  func(*ai.Model)
	opts   func(*AnthropicOptions)
	system string
	tools  []ai.Tool
	ctx    context.Context
}

// turn runs the conversation so far and returns the reply without adding it.
func (h *threadHarness) turn(in threadTurn) *ai.AssistantMessage {
	h.t.Helper()
	model := &ai.Model{ID: "claude-test", Api: ai.APIAnthropicMessages, Provider: "anthropic",
		BaseURL: "https://api.anthropic.com", Input: []string{"text"}, ContextWindow: 200000, MaxTokens: 100}
	if in.model != nil {
		in.model(model)
	}
	opts := apiKeyOptions("test-key")
	opts.HTTPClient, opts.SessionID = h, h.session
	if in.opts != nil {
		in.opts(opts)
	}
	if in.system == "" {
		in.system = "You are a test assistant."
	}
	if in.tools == nil {
		in.tools = []ai.Tool{strictFallbackTool("lookup", "")}
	}
	if in.ctx == nil {
		in.ctx = context.Background()
	}
	return StreamAnthropic(in.ctx, model, ai.NormalizeContext(ai.Context{
		SystemPrompt: in.system, Tools: in.tools, Messages: slices.Clone(h.messages),
	}), opts).Result()
}

// say adds the messages, runs a turn and adds its reply.
func (h *threadHarness) say(in threadTurn, messages ...ai.Message) *ai.AssistantMessage {
	h.t.Helper()
	h.messages = append(h.messages, messages...)
	reply := h.turn(in)
	h.messages = append(h.messages, *reply)
	return reply
}

func (h *threadHarness) wantThreads(want ...string) {
	h.t.Helper()
	got := []string{}
	for _, r := range h.requests {
		got = append(got, r.thread())
	}
	if !slices.Equal(got, want) {
		h.t.Fatalf("threads = %q, want %q", got, want)
	}
}

func threadUser(text string) ai.Message { return ai.NewUserText(text, 1) }

func TestAnthropicThreadContinuesWithOnlyTheNewMessages(t *testing.T) {
	h := newThreadHarness(t)
	h.say(threadTurn{}, threadUser("first"))
	if reply := h.say(threadTurn{}, threadUser("second")); reply.StopReason != ai.StopStop {
		t.Fatalf("reply: %+v", reply)
	}
	h.say(threadTurn{}, threadUser("third"))
	h.wantThreads("create", "continue msg_1", "continue msg_2")
	create, next := h.requests[0], h.requests[1]
	if create.body["system"] == nil || create.body["tools"] == nil {
		t.Fatalf("create lacks system or tools: %v", create.body)
	}
	if next.body["system"] != nil || next.body["tools"] != nil {
		t.Fatalf("continue repeats system or tools: %v", next.body)
	}
	expectJSONEqual(t, "messages", next.body["messages"],
		`[{"role":"user","content":[{"type":"text","text":"second","cache_control":{"type":"ephemeral"}}]}]`)
	if !slices.Contains(create.betas, messageThreadsBeta) || !slices.Equal(create.betas, next.betas) {
		t.Fatalf("betas %v, then %v", create.betas, next.betas)
	}
}

// The reply's tool calls are hashed as the next request sends them, also under
// Claude Code's names.
func TestAnthropicThreadContinuesAfterToolCalls(t *testing.T) {
	for name, opts := range map[string]func(*AnthropicOptions){
		"api key": nil,
		"oauth":   func(o *AnthropicOptions) { o.APIKey = "sk-ant-oat-test" },
	} {
		t.Run(name, func(t *testing.T) {
			h := newThreadHarness(t)
			h.queue = []threadReply{threadAnswer("msg_tool", threadToolCall("toolu_1", "Read"))}
			turn := threadTurn{opts: opts, tools: []ai.Tool{strictFallbackTool("read", "")}}
			if first := h.say(turn, threadUser("read it")); first.StopReason != ai.StopToolUse {
				t.Fatalf("reply: %+v", first)
			}
			h.say(turn, ai.ToolResultMessage{ToolCallID: "toolu_1", ToolName: "read", Content: ai.ContentList{ai.TextContent{Text: "result"}}, Timestamp: 1})
			h.wantThreads("create", "continue msg_tool")
			messages := jsonItems(h.requests[1].body["messages"])
			if len(messages) != 1 || jsonItems(messages[0]["content"])[0]["type"] != "tool_result" {
				t.Fatalf("messages = %v", messages)
			}
		})
	}
}

func TestAnthropicThreadContinuesWhenTheEffortChanges(t *testing.T) {
	h := newThreadHarness(t)
	turn := func(effort string) threadTurn {
		return threadTurn{
			model: func(m *ai.Model) {
				m.Reasoning = true
				m.Compat = json.RawMessage(`{"forceAdaptiveThinking":true,"supportsMidConvoEffort":true}`)
			},
			opts: func(o *AnthropicOptions) { o.ThinkingProvided, o.ThinkingEnabled, o.Effort = true, true, effort },
		}
	}
	h.say(turn("high"), threadUser("first"))
	h.say(turn("low"), threadUser("second"))
	h.wantThreads("create", "continue msg_1")
	if messages := jsonItems(h.requests[1].body["messages"]); len(messages) != 2 || messages[0]["role"] != "user" {
		t.Fatalf("messages = %v", messages)
	}
}

func TestAnthropicThreadContinuesAcrossANativeToolChange(t *testing.T) {
	h := newThreadHarness(t)
	turn := threadTurn{model: func(m *ai.Model) {
		m.Compat = json.RawMessage(`{"supportsMidConvoSystemMessages":true,"supportsMidConvoToolChanges":true}`)
	}}
	h.say(turn, threadUser("first"))
	h.say(turn, ai.SystemMessage{Content: ai.ContentList{ai.TextContent{Text: "Update"}}, ToolsAdded: []ai.Tool{strictFallbackTool("other", "")}, Timestamp: 2}, threadUser("second"))
	h.wantThreads("create", "continue msg_1")
	raw, _ := json.Marshal(h.requests[1].body["messages"])
	if !strings.Contains(string(raw), "tool_addition") {
		t.Fatalf("messages = %s", raw)
	}
}

func TestAnthropicThreadStartsAnewWhenSomethingChanges(t *testing.T) {
	thinking := func(budget int) threadTurn {
		return threadTurn{model: func(m *ai.Model) { m.Reasoning = true },
			opts: func(o *AnthropicOptions) {
				o.ThinkingProvided, o.ThinkingEnabled, o.ThinkingBudgetTokens = true, true, budget
			}}
	}
	for name, turns := range map[string][2]threadTurn{
		"system prompt":   {{}, {system: "Different prompt."}},
		"tools":           {{}, {tools: []ai.Tool{strictFallbackTool("lookup", ""), strictFallbackTool("other", "")}}},
		"model":           {{}, {model: func(m *ai.Model) { m.ID = "claude-other" }}},
		"endpoint":        {{}, {model: func(m *ai.Model) { m.BaseURL = "https://eu.api.anthropic.com" }}},
		"tool choice":     {{}, {opts: func(o *AnthropicOptions) { o.ToolChoice = "any" }}},
		"cache retention": {{}, {opts: func(o *AnthropicOptions) { o.CacheRetention = ai.CacheLong }}},
		"thinking level":  {thinking(1024), thinking(2048)},
	} {
		t.Run(name, func(t *testing.T) {
			h := newThreadHarness(t)
			h.say(turns[0], threadUser("first"))
			h.say(turns[1], threadUser("second"))
			h.wantThreads("create", "create")
			if n := len(jsonItems(h.requests[1].body["messages"])); n != 3 {
				t.Fatalf("%d messages", n)
			}
		})
	}
	t.Run("history", func(t *testing.T) {
		h := newThreadHarness(t)
		h.say(threadTurn{}, threadUser("first"))
		h.messages[0] = threadUser("edited")
		h.say(threadTurn{}, threadUser("second"))
		h.wantThreads("create", "create")
	})
	t.Run("nothing new", func(t *testing.T) {
		h := newThreadHarness(t)
		h.say(threadTurn{}, threadUser("first"))
		h.turn(threadTurn{})
		h.wantThreads("create", "create")
	})
}

func TestAnthropicThreadRejections(t *testing.T) {
	const unknownField = "thread: Extra inputs are not permitted"
	for _, tc := range []struct {
		message, code string
		status        int
		off           bool
	}{
		{"rejected", "thread_not_found", 404, false},
		{"rejected", "thread_already_continued", 400, false},
		{"rejected", "thread_continue_in_flight", 400, false},
		{"rejected", "thread_fingerprint_mismatch", 400, false},
		{"rejected", "thread_unsupported_request", 400, true},
		{unknownField, "", 400, true},
	} {
		t.Run(tc.code, func(t *testing.T) {
			h := newThreadHarness(t)
			h.say(threadTurn{}, threadUser("first"))
			h.queue = []threadReply{threadError(tc.status, tc.message, tc.code)}
			payloads := 0
			reply := h.say(threadTurn{opts: func(o *AnthropicOptions) {
				o.OnPayload = func(any, *ai.Model) (any, error) { payloads++; return nil, nil }
			}}, threadUser("second"))
			if reply.StopReason != ai.StopStop || payloads != 1 {
				t.Fatalf("%d payloads, reply %+v", payloads, reply)
			}
			reason := tc.code
			if reason == "" {
				reason = "400"
			}
			if len(reply.Diagnostics) != 1 || reply.Diagnostics[0].Type != "anthropic_thread_fallback" ||
				!reflect.DeepEqual(reply.Diagnostics[0].Details, ai.OrderedObject{{Key: "reason", Value: reason}}) {
				t.Fatalf("diagnostics = %+v", reply.Diagnostics)
			}
			resend := h.requests[2]
			if len(jsonItems(resend.body["messages"])) != 3 || resend.body["system"] == nil {
				t.Fatalf("the resend is not the full request: %v", resend.body)
			}
			h.say(threadTurn{}, threadUser("third"))
			if tc.off {
				h.wantThreads("create", "continue msg_1", "", "")
			} else {
				h.wantThreads("create", "continue msg_1", "create", "continue msg_3")
			}
			if !slices.Equal(h.requests[3].betas, h.requests[0].betas) {
				t.Fatalf("betas changed: %v", h.requests[3].betas)
			}
		})
	}

	t.Run("a failed resend keeps threads on", func(t *testing.T) {
		h := newThreadHarness(t)
		h.say(threadTurn{}, threadUser("first"))
		h.queue = []threadReply{threadError(400, unknownField, ""), threadError(400, "Real problem", "")}
		h.messages = append(h.messages, threadUser("second"))
		if failed := h.turn(threadTurn{}); failed.StopReason != ai.StopError || !strings.Contains(failed.ErrorMessage, "Real problem") {
			t.Fatalf("reply: %+v", failed)
		}
		h.turn(threadTurn{})
		h.wantThreads("create", "continue msg_1", "", "create")
	})
	t.Run("not about the thread", func(t *testing.T) {
		h := newThreadHarness(t)
		h.say(threadTurn{}, threadUser("first"))
		h.queue = []threadReply{threadError(400, "prompt is too long", "")}
		h.messages = append(h.messages, threadUser("second"))
		if failed := h.turn(threadTurn{}); failed.StopReason != ai.StopError || failed.Diagnostics != nil {
			t.Fatalf("reply: %+v", failed)
		}
		h.turn(threadTurn{})
		h.wantThreads("create", "continue msg_1", "create")
	})
	t.Run("strict tool limits", func(t *testing.T) {
		h := newThreadHarness(t)
		h.queue = []threadReply{threadError(400, strictGrammarError, "")}
		reply := h.say(threadTurn{
			model: func(m *ai.Model) { m.Compat = json.RawMessage(`{"supportsStrictTools":true}`) },
			tools: []ai.Tool{strictFallbackTool("lookup", ai.ConstrainedSamplingPrefer)},
		}, threadUser("first"))
		if reply.StopReason != ai.StopStop || len(reply.Diagnostics) != 1 || reply.Diagnostics[0].Type != "anthropic_strict_tools_fallback" {
			t.Fatalf("reply: %+v", reply)
		}
		h.wantThreads("create", "create")
	})
	t.Run("an explicit beta header without threads", func(t *testing.T) {
		h := newThreadHarness(t)
		beta := "fine-grained-tool-streaming-2025-05-14"
		turn := threadTurn{opts: func(o *AnthropicOptions) { o.Headers = ai.ProviderHeaders{"anthropic-beta": &beta} }}
		h.queue = []threadReply{threadError(400, unknownField, "")}
		h.say(turn, threadUser("first"))
		h.say(turn, threadUser("second"))
		h.wantThreads("create", "", "")
	})
}

func TestAnthropicThreadDoesNotContinueAnUncleanReply(t *testing.T) {
	const stop = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	for name, reply := range map[string]threadReply{
		"stream error":   threadStream("msg_bad", "", "", "end_turn", "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"),
		"early end":      threadStream("msg_bad", "", "", "end_turn", ""),
		"refusal":        threadStream("msg_bad", "", "", "refusal", stop),
		"fallback model": threadStream("msg_bad", "claude-fallback", "", "end_turn", stop),
	} {
		t.Run(name, func(t *testing.T) {
			h := newThreadHarness(t)
			h.queue = []threadReply{reply}
			h.say(threadTurn{}, threadUser("first"))
			h.say(threadTurn{}, threadUser("second"))
			h.wantThreads("create", "create")
		})
	}
	t.Run("aborted", func(t *testing.T) {
		h := newThreadHarness(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		aborted := h.say(threadTurn{ctx: ctx, opts: func(o *AnthropicOptions) {
			o.OnProviderStreamEvent = func(any, *ai.Model) error { cancel(); return nil }
		}}, threadUser("first"))
		if aborted.StopReason != ai.StopAborted {
			t.Fatalf("reply: %+v", aborted)
		}
		h.say(threadTurn{}, threadUser("second"))
		h.wantThreads("create", "create")
	})
}

func TestAnthropicThreadsOnlyWhereTheyApply(t *testing.T) {
	for name, tc := range map[string]struct {
		turn threadTurn
		want string
	}{
		"no cache":       {threadTurn{opts: func(o *AnthropicOptions) { o.CacheRetention = ai.CacheNone }}, ""},
		"no session":     {threadTurn{opts: func(o *AnthropicOptions) { o.SessionID = "" }}, ""},
		"gateway":        {threadTurn{model: func(m *ai.Model) { m.BaseURL = "https://gateway.example.com" }}, ""},
		"other provider": {threadTurn{model: func(m *ai.Model) { m.Provider = "anthropic-1-api" }}, "create"},
		"compat on": {threadTurn{model: func(m *ai.Model) {
			m.BaseURL, m.Compat = "https://gateway.example.com", json.RawMessage(`{"supportsMessageThreads":true}`)
		}}, "create"},
		"compat off": {threadTurn{model: func(m *ai.Model) { m.Compat = json.RawMessage(`{"supportsMessageThreads":false}`) }}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newThreadHarness(t)
			h.say(tc.turn, threadUser("first"))
			h.wantThreads(tc.want)
			if got := slices.Contains(h.requests[0].betas, messageThreadsBeta); got != (tc.want != "") {
				t.Fatalf("betas = %v", h.requests[0].betas)
			}
		})
	}
}

// A request that opts out goes in full and leaves the reply to continue.
func TestAnthropicThreadDisableContinuation(t *testing.T) {
	h := newThreadHarness(t)
	h.say(threadTurn{}, threadUser("first"))
	h.turn(threadTurn{opts: func(o *AnthropicOptions) { o.DisableContinuation = true }})
	h.say(threadTurn{}, threadUser("second"))
	h.wantThreads("create", "", "continue msg_1")
	if !slices.Equal(h.requests[0].betas, h.requests[1].betas) {
		t.Fatalf("betas = %v", h.requests[1].betas)
	}
}

func TestSessionStatesAreBounded(t *testing.T) {
	s := newSessionStates[int]()
	s.max = 2
	s.set("a", 1)
	s.set("b", 2)
	s.set("a", 3)
	s.set("c", 4)
	if _, ok := s.get("b"); ok {
		t.Error("the least recently set session stayed")
	}
	if v, ok := s.get("a"); !ok || v != 3 {
		t.Errorf("a = %d, %v", v, ok)
	}
	ai.CleanupSessionResources("a")
	if _, ok := s.get("a"); ok {
		t.Error("a session survived its cleanup")
	}
	if _, ok := s.get("c"); !ok {
		t.Error("the cleanup of one session freed another")
	}
	ai.CleanupSessionResources("")
	if len(s.entries) != 0 || s.order.Len() != 0 {
		t.Error("sessions survived the full cleanup")
	}
}

// A session whose strict tools were rejected sends "prefer" tools non-strict
// right away, until its resources are cleaned up (pi 45344bd3a).
func TestAnthropicRemembersStrictToolLimits(t *testing.T) {
	t.Cleanup(func() { ai.CleanupSessionResources("") })
	h := newStrictFallbackHarness(t, strictFallbackRejectFirst)
	send := func(session string) {
		t.Helper()
		opts := strictFallbackOptions()
		opts.SessionID = session
		StreamAnthropic(context.Background(), strictFallbackModel(h.server.URL),
			strictFallbackContext(strictFallbackTool("lookup", ai.ConstrainedSamplingPrefer)), opts).Result()
	}
	send("s")
	send("s")
	send("other")
	ai.CleanupSessionResources("s")
	send("s")
	var strict []bool
	for _, body := range h.bodies() {
		strict = append(strict, payloadTools(body)[0]["strict"] == true)
	}
	if want := []bool{true, false, false, true, true}; !slices.Equal(strict, want) {
		t.Fatalf("strict = %v, want %v", strict, want)
	}
}

func TestAnthropicClaudeCodeToolNamesOff(t *testing.T) {
	off := false
	model := &ai.Model{ID: "claude-x", Api: ai.APIAnthropicMessages, Provider: "anthropic", Input: []string{"text"}, MaxTokens: 100}
	req := ai.Context{Messages: []ai.Message{ai.NewUserText("hi", 1)}, Tools: []ai.Tool{strictFallbackTool("bash", "")}}
	for want, opts := range map[string]*AnthropicOptions{"Bash": {}, "bash": {ClaudeCodeToolNames: &off}} {
		tools, _ := mustBuildAnthropicParams(t, model, req, true, opts)["tools"].([]map[string]any)
		if tools[0]["name"] != want {
			t.Errorf("name = %v, want %s", tools[0]["name"], want)
		}
	}
}

// Non-strict tools keep the root keywords nested schemas depend on, and no
// other (pi 4a6a58eb5, aa47cedce, 4245b07b4).
func TestAnthropicInputSchemaKeepsSharedDefinitions(t *testing.T) {
	var parameters ai.Schema
	const kept = `"type":"object","properties":{"a":{"$ref":"#/$defs/a"}},"required":[],"additionalProperties":{"type":"string"},` +
		`"$schema":"http://json-schema.org/draft-07/schema#","$defs":{"a":{"type":"string"}},"definitions":{"b":{"type":"number"}}`
	if err := json.Unmarshal([]byte(`{`+kept+`,"anyOf":[{"required":["a"]}],"title":"T"}`), &parameters); err != nil {
		t.Fatal(err)
	}
	tools, err := convertAnthropicTools([]ai.Tool{{Name: "t", Parameters: &parameters}}, false, false, false, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(tools[0]["input_schema"])
	var got any
	_ = json.Unmarshal(raw, &got)
	expectJSONEqual(t, "input_schema", got, `{`+kept+`}`)
}
