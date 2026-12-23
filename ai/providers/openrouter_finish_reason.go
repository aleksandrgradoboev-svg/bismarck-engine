package providers

import (
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// OpenRouter's native_finish_reason: the upstream provider's own finish reason,
// sent next to the OpenAI-style finish_reason it is normalized into (pi
// openrouter-finish-reason.ts). Recorded for diagnostics, and used to catch
// upstream failures that OpenRouter reports as an empty stop.

// applyOpenRouterNativeFinishReason records a native finish reason that differs
// from finishReason on a message whose stop reason was already mapped from it:
// rawStopReason becomes e.g. "stop.MALFORMED_RESPONSE", and an error message
// gets the native reason appended — not replaced, since retry matching relies
// on its prefix.
func applyOpenRouterNativeFinishReason(message *ai.AssistantMessage, finishReason any, native string) {
	if finishReason == native {
		return
	}
	text, _ := jstext.ToString(finishReason)
	message.RawStopReason = text + "." + native
	if message.StopReason == ai.StopError && message.ErrorMessage != "" {
		message.ErrorMessage += " (native_finish_reason: " + native + ")"
	}
}

// flagOpenRouterEmptyStop turns a stop with the native reason
// MALFORMED_RESPONSE and no visible output into a retryable error. OpenRouter
// reports Gemini's transient failure as finish_reason "stop" once reasoning has
// streamed, which would end the turn silently with only a thinking block.
func flagOpenRouterEmptyStop(message *ai.AssistantMessage, native string) {
	if message.StopReason != ai.StopStop || strings.ToLower(native) != "malformed_response" {
		return
	}
	for _, c := range message.Content {
		switch block := c.(type) {
		case ai.ToolCall:
			return
		case ai.TextContent:
			if jstext.Trim(block.Text) != "" {
				return
			}
		}
	}
	message.StopReason = ai.StopError
	message.ErrorMessage = "OpenRouter returned an empty response (native_finish_reason: " + native + ")"
}
