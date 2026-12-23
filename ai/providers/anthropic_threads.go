package providers

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// Message threads (pi anthropic-messages.ts, upstream a758f3ae4, 49fe0a237):
// the server keeps the conversation of a thread, so a request can continue from
// the previous reply and send only the new messages. The full request is still
// built; prepareAnthropicThread compares it with the session's previous one and
// sends only the new part when nothing earlier changed.

const messageThreadsBeta = "message-threads-2026-08-12"

// anthropicThreadState is where a session's next request can continue, or off
// after the endpoint rejected threads.
type anthropicThreadState struct {
	off bool
	// prefixCount is the number of messages in the last full request as sent
	// plus the converted reply; prefixHash covers them and the settings.
	prefixCount int
	prefixHash  [sha256.Size]byte
	// replyID is the id of the reply to continue from.
	replyID string
}

var anthropicThreads = newSessionStates[anthropicThreadState]()

// anthropicThread is one prepared thread request; body is what goes out.
type anthropicThread struct {
	sessionID string
	body      map[string]any
}

// hashAnthropicThreadPrefix hashes everything a continue builds on: the settings
// that must stay the same within a thread, as sent, and the messages the server
// already holds, normalized so that messages that mean the same to the API hash
// the same. A continue omits system and tools and the server keeps the thread's
// own, so only this check can notice a change to them. ok is false for a body
// that does not encode.
func hashAnthropicThreadPrefix(model *ai.Model, params map[string]any, messages []json.RawMessage) (hash [sha256.Size]byte, ok bool) {
	settings := []any{model.Provider, model.BaseURL}
	for _, key := range []string{"model", "system", "tools", "thinking", "output_config", "tool_choice", "betas", "fallbacks"} {
		value, present := params[key]
		settings = append(settings, present, value)
	}
	conversation := make([]any, len(messages))
	for i, message := range messages {
		decoder := json.NewDecoder(strings.NewReader(string(message)))
		decoder.UseNumber()
		var value any
		if decoder.Decode(&value) != nil {
			return hash, false
		}
		conversation[i] = normalizeThreadValue(value)
	}
	raw, err := json.Marshal([]any{settings, conversation})
	if err != nil {
		return hash, false
	}
	return sha256.Sum256(raw), true
}

// normalizeThreadValue drops the cache markers, which move to the newest message
// with every request, and writes string content as the one text block it is sent
// as while it carries such a marker.
func normalizeThreadValue(value any) any {
	switch v := value.(type) {
	case []any:
		for i := range v {
			v[i] = normalizeThreadValue(v[i])
		}
	case map[string]any:
		delete(v, "cache_control")
		for key, member := range v {
			if text, ok := member.(string); ok && key == "content" {
				v[key] = []any{map[string]any{"type": "text", "text": text}}
			} else {
				v[key] = normalizeThreadValue(member)
			}
		}
	}
	return value
}

// anthropicThreadMessages are the messages of a request body, each as encoded.
func anthropicThreadMessages(params map[string]any) ([]json.RawMessage, bool) {
	raw, err := json.Marshal(params["messages"])
	if err != nil {
		return nil, false
	}
	var messages []json.RawMessage
	return messages, json.Unmarshal(raw, &messages) == nil
}

func createAnthropicThread(sessionID string, params map[string]any) *anthropicThread {
	body := maps.Clone(params)
	body["thread"] = map[string]any{"type": "create"}
	return &anthropicThread{sessionID: sessionID, body: body}
}

// prepareAnthropicThread returns the thread request for params: one that
// continues the session's last reply when the conversation up to it is
// unchanged, a new thread otherwise, and nil once the endpoint rejected threads.
func prepareAnthropicThread(model *ai.Model, sessionID string, params map[string]any) *anthropicThread {
	state, known := anthropicThreads.get(sessionID)
	if state.off {
		return nil
	}
	if !known {
		return createAnthropicThread(sessionID, params)
	}
	messages, ok := anthropicThreadMessages(params)
	if !ok || len(messages) <= state.prefixCount {
		return createAnthropicThread(sessionID, params)
	}
	if hash, ok := hashAnthropicThreadPrefix(model, params, messages[:state.prefixCount]); !ok || hash != state.prefixHash {
		return createAnthropicThread(sessionID, params)
	}
	// Each reply can be continued once; a concurrent request that took it first
	// leaves this one a thread of its own.
	if !anthropicThreads.take(sessionID, func(s anthropicThreadState) bool { return s == state }) {
		return createAnthropicThread(sessionID, params)
	}
	body := maps.Clone(params)
	delete(body, "system")
	delete(body, "tools")
	body["messages"] = messages[state.prefixCount:]
	body["thread"] = map[string]any{"type": "continue", "previous_message_id": state.replyID}
	return &anthropicThread{sessionID: sessionID, body: body}
}

// anthropicThreadRejection tells what a non-2xx answer to a thread request says
// about the thread: startNew when a new thread fixes it (expired, raced, or a
// fixed setting changed), unsupported when the endpoint can't use threads. Any
// other error is not about the thread, and resending would only fail again.
// reason is the diagnostic's.
func anthropicThreadRejection(status int, body []byte) (startNew, unsupported bool, reason string) {
	var envelope struct {
		Error struct {
			Details struct {
				Code json.RawMessage `json:"error_code"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &envelope)
	code, hasCode := jsonStringValue(envelope.Error.Details.Code)
	if !hasCode {
		// An endpoint that doesn't know the field rejects it without a code
		// ("thread: Extra inputs are not permitted").
		return false, status == http.StatusBadRequest && strings.Contains(anthropicAPIErrorMessage(status, body, false), "thread"),
			strconv.Itoa(status)
	}
	switch code {
	case "thread_not_found", "thread_already_continued", "thread_continue_in_flight", "thread_fingerprint_mismatch":
		return true, false, code
	}
	return false, code == "thread_unsupported_request", code
}

// recordAnthropicThreadReply records where the session's next request can
// continue: after output, the clean reply to the thread request whose full
// request was params.
func recordAnthropicThreadReply(model *ai.Model, sessionID string, params map[string]any, output *ai.AssistantMessage, claudeCodeToolNames, allowEmptySignature bool) {
	// ResponseModel is set only when a fallback model answered; the server does
	// not store those replies, so they cannot be continued.
	if output.ResponseID == "" || output.ResponseModel != "" {
		return
	}
	// The reply is converted as the next request will, keeping only the assistant
	// message (transformMessages adds placeholder results for tool calls).
	converted, _, err := convertAnthropicMessages(transformMessages([]ai.Message{*output}, model, normalizeToolCallID),
		claudeCodeToolNames, nil, allowEmptySignature, "", nil)
	prefix, ok := anthropicThreadMessages(params)
	if err != nil || !ok {
		return
	}
	for _, message := range converted {
		if message["role"] != "assistant" {
			continue
		}
		raw, err := json.Marshal(message)
		if err != nil {
			return
		}
		prefix = append(prefix, raw)
	}
	if hash, ok := hashAnthropicThreadPrefix(model, params, prefix); ok {
		anthropicThreads.set(sessionID, anthropicThreadState{prefixCount: len(prefix), prefixHash: hash, replyID: output.ResponseID})
	}
}
