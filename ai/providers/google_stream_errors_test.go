package providers

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// sseDoer answers every request 200 with an event stream, as pi's tests'
// custom fetch does, and counts the requests.
type sseDoer struct {
	body  string
	calls int
}

func (d *sseDoer) Do(*http.Request) (*http.Response, error) {
	d.calls++
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(d.body)),
	}, nil
}

func streamGoogleFrom(t *testing.T, body string) (*ai.AssistantMessage, *sseDoer) {
	t.Helper()
	doer := &sseDoer{body: body}
	model := &ai.Model{
		ID: "test-model", Name: "Test Model", Api: ai.APIGoogleGenerativeAI, Provider: "test-provider",
		BaseURL: "https://upstream.test/v1", Input: []string{"text"}, ContextWindow: 10_000, MaxTokens: 1_000,
	}
	req := ai.NormalizeContext(ai.Context{Messages: []ai.Message{ai.NewUserText("hello", 1)}})
	opts := &GoogleOptions{StreamOptions: ai.StreamOptions{ProviderRequestOptions: ai.ProviderRequestOptions{
		APIKey: "test-key", HTTPClient: doer,
	}}}
	return StreamGoogle(context.Background(), model, req, opts).Result(), doer
}

// TestGoogleStreamErrorsTellABlockedPromptFromAnEmptyStream transliterates
// google-stream-errors.test.ts (upstream 117eac3a0): a blocked prompt is
// reported as one and not retried, a stream with nothing in it is.
func TestGoogleStreamErrorsTellABlockedPromptFromAnEmptyStream(t *testing.T) {
	blocked, _ := streamGoogleFrom(t, `data: {"promptFeedback":{"blockReason":"PROHIBITED_CONTENT",`+
		`"safetyRatings":[{"category":"HARM_CATEGORY_SEXUALLY_EXPLICIT","probability":"HIGH"}]}}`+"\n\n")
	empty, _ := streamGoogleFrom(t, "")
	for _, tc := range []struct {
		name      string
		message   *ai.AssistantMessage
		want      string
		retryable bool
	}{
		{"blocked", blocked, "Google prompt blocked: PROHIBITED_CONTENT. Safety rating: HARM_CATEGORY_SEXUALLY_EXPLICIT (HIGH)", false},
		{"empty", empty, "Google stream ended without a finish reason after receiving 0 chunks", true},
	} {
		if tc.message.StopReason != ai.StopError || tc.message.ErrorMessage != tc.want {
			t.Errorf("%s: %s %q, want error %q", tc.name, tc.message.StopReason, tc.message.ErrorMessage, tc.want)
		}
		if got := ai.IsRetryableAssistantError(*tc.message); got != tc.retryable {
			t.Errorf("%s: retryable %v, want %v", tc.name, got, tc.retryable)
		}
	}
}

// TestGoogleContinuationEndsTheTurnAsLength transliterates
// google-stop-reason-continuation.test.ts (upstream f72f799a): CONTINUATION is
// length, like MAX_TOKENS, and no continuation request follows.
func TestGoogleContinuationEndsTheTurnAsLength(t *testing.T) {
	final, doer := streamGoogleFrom(t, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]},`+
		`"finishReason":"CONTINUATION","continuationToken":"token-1"}]}`+"\n\n")
	if final.StopReason != ai.StopLength {
		t.Errorf("stop %s %q, want length", final.StopReason, final.ErrorMessage)
	}
	if doer.calls != 1 {
		t.Errorf("%d requests, want 1", doer.calls)
	}
}
