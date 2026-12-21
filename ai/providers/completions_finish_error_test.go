package providers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// pi 4f3d2be9a's openai-completions-raw-stop-reason.test.ts cases (#12206): a
// stream ending with finish_reason "error" fails with "Provider
// finish_reason: error", which the retry classifier retries; content_filter
// fails too but is not retried.
func TestCompletionsFinishReasonErrorIsRetryableLikePi(t *testing.T) {
	for _, tc := range []struct {
		reason    string
		message   string
		retryable bool
	}{
		{"error", "Provider finish_reason: error", true},
		{"content_filter", "Provider finish_reason: content_filter", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("content-type", "text/event-stream")
				io.WriteString(w, `data: {"id":"chatcmpl-3","choices":[{"index":0,"delta":{},"finish_reason":"`+tc.reason+`"}]}`+"\n\ndata: [DONE]\n\n")
			}))
			defer server.Close()
			model := openaiStreamModel("completions", server.URL+"/v1")
			opts := &ai.SimpleStreamOptions{}
			opts.APIKey = "test"
			final := StreamSimpleOpenAICompletions(context.Background(), model,
				ai.NormalizeContext(ai.Context{Messages: []ai.Message{ai.NewUserText("hi", 1)}}), opts).Result()
			if final.StopReason != ai.StopError || final.RawStopReason != tc.reason || final.ErrorMessage != tc.message {
				t.Fatalf("stop %s raw %q message %q; pi error %q %q", final.StopReason, final.RawStopReason, final.ErrorMessage, tc.reason, tc.message)
			}
			if got := ai.IsRetryableAssistantError(*final); got != tc.retryable {
				t.Fatalf("retryable %v, pi %v", got, tc.retryable)
			}
		})
	}
}
