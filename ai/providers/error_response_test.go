package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// errorResponseCaptureFile is written by testdata/error-response/capture.mts,
// which runs real pi's SDK adapters at the sha against a loopback server.
const errorResponseCaptureFile = "testdata/error-response/error-response-bd6ea5c9.json"

type errorResponseCapture struct {
	SHA  string `json:"sha"`
	Rows []struct {
		Name             string            `json:"name"`
		Status           int               `json:"status"`
		Headers          map[string]string `json:"headers"`
		Body             string            `json:"body"`
		MaxRetries       int               `json:"maxRetries"`
		OnResponseThrows bool              `json:"onResponseThrows"`
		CustomNullBody   bool              `json:"customNullBody"`
	} `json:"rows"`
	Runs []errorResponseRun `json:"runs"`
}

type errorResponseRun struct {
	Adapter    string `json:"adapter"`
	Row        string `json:"row"`
	Requests   int    `json:"requests"`
	OnResponse []struct {
		Status      int                `json:"status"`
		Headers     map[string]*string `json:"headers"`
		HeaderCount int                `json:"headerCount"`
	} `json:"onResponse"`
	Events       []string `json:"events"`
	StopReason   string   `json:"stopReason"`
	ErrorMessage *string  `json:"errorMessage"`
}

// countingNullBodyDoer answers every request with status and a nil Body,
// counting the requests: pi's custom fetch answering `new Response(null, { status })`.
type countingNullBodyDoer struct {
	status   int
	requests *atomic.Int32
}

func (d countingNullBodyDoer) Do(req *http.Request) (*http.Response, error) {
	d.requests.Add(1)
	return nullBodyDoer(d.status).Do(req)
}

// pi's SDK adapters report every attempt that failed with an HTTP status to
// onResponse, before the retry decision, and a throw from it fails the stream
// with the throw (upstream 8a57d42a, #12376). Google's records carry no
// headers: @google/genai's ApiError has none.
func TestErrorResponsesReachOnResponseLikePi(t *testing.T) {
	raw, err := os.ReadFile(errorResponseCaptureFile)
	if err != nil {
		t.Fatalf("read %s: %v (regenerate it with testdata/error-response/capture.mts)", errorResponseCaptureFile, err)
	}
	var capture errorResponseCapture
	if err := json.Unmarshal(raw, &capture); err != nil {
		t.Fatalf("decode %s: %v", errorResponseCaptureFile, err)
	}
	if len(capture.Runs) == 0 {
		t.Fatalf("%s has no runs", errorResponseCaptureFile)
	}
	rows := map[string]int{}
	for i, row := range capture.Rows {
		rows[row.Name] = i
	}
	for _, run := range capture.Runs {
		row := capture.Rows[rows[run.Row]]
		t.Run(run.Adapter+"/"+run.Row, func(t *testing.T) {
			if run.Adapter == "google" && row.CustomNullBody {
				// pi's Google adapters take a custom fetch since f72f799a
				// (#12103); this one still refuses it before any request.
				// Queued in docs/sync-v1.10.0.md.
				t.Skip("google custom fetch: upstream f72f799a not ported yet")
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				io.Copy(io.Discard, r.Body)
				for name, value := range row.Headers {
					w.Header().Set(name, value)
				}
				w.WriteHeader(row.Status)
				io.WriteString(w, row.Body)
			}))
			defer server.Close()

			api := map[string]ai.Api{
				"completions": ai.APIOpenAICompletions,
				"responses":   ai.APIOpenAIResponses,
				"anthropic":   ai.APIAnthropicMessages,
				"google":      ai.APIGoogleGenerativeAI,
			}[run.Adapter]
			model := &ai.Model{
				ID: "test-model", Name: "Test Model", Api: api, Provider: "test", BaseURL: server.URL,
				Input: []string{"text"}, ContextWindow: 1000, MaxTokens: 100,
			}
			type call struct {
				status  int
				headers map[string]string
			}
			var calls []call
			opts := &ai.SimpleStreamOptions{}
			opts.APIKey = "test-key"
			opts.MaxRetries = row.MaxRetries
			opts.OnResponse = func(response ai.ProviderResponse, got *ai.Model) error {
				if got != model {
					t.Errorf("onResponse got another model")
				}
				calls = append(calls, call{response.Status, response.Headers})
				if row.OnResponseThrows {
					return errors.New("response veto")
				}
				return nil
			}
			if row.CustomNullBody {
				opts.HTTPClient = countingNullBodyDoer{row.Status, &requests}
			}
			req := ai.NormalizeContext(ai.Context{Messages: []ai.Message{ai.NewUserText("hi", 1)}})
			var stream *ai.AssistantMessageEventStream
			switch run.Adapter {
			case "completions":
				stream = StreamSimpleOpenAICompletions(context.Background(), model, req, opts)
			case "responses":
				stream = StreamSimpleOpenAIResponses(context.Background(), model, req, opts)
			case "anthropic":
				stream = StreamSimpleAnthropic(context.Background(), model, req, opts)
			case "google":
				stream = StreamSimpleGoogle(context.Background(), model, req, opts)
			default:
				t.Fatalf("no adapter %q", run.Adapter)
			}
			var events []string
			for event := range stream.Events() {
				events = append(events, string(event.Type))
			}
			final := stream.Result()

			if got := int(requests.Load()); got != run.Requests {
				t.Errorf("requests %d, pi %d", got, run.Requests)
			}
			if len(calls) != len(run.OnResponse) {
				t.Fatalf("onResponse ran %d times, pi %d", len(calls), len(run.OnResponse))
			}
			for i, want := range run.OnResponse {
				got := calls[i]
				if got.status != want.Status {
					t.Errorf("call %d: status %d, pi %d", i, got.status, want.Status)
				}
				if want.HeaderCount == 0 && len(got.headers) != 0 {
					t.Errorf("call %d: headers %v, pi {}", i, got.headers)
				}
				for name, value := range want.Headers {
					gotValue, ok := got.headers[name]
					if (value == nil) == ok || (value != nil && gotValue != *value) {
						t.Errorf("call %d: header %s = %q (present %v), pi %v", i, name, gotValue, ok, fmtOptional(value))
					}
				}
			}
			if !slices.Equal(events, run.Events) {
				t.Errorf("events %v, pi %v", events, run.Events)
			}
			if string(final.StopReason) != run.StopReason {
				t.Errorf("stop %s, pi %s", final.StopReason, run.StopReason)
			}
			// The message: the veto as pi's; otherwise each adapter's own error
			// wording, which the other oracles of this package compare.
			if row.OnResponseThrows && (run.ErrorMessage == nil || final.ErrorMessage != *run.ErrorMessage) {
				t.Errorf("error %q, pi %v", final.ErrorMessage, fmtOptional(run.ErrorMessage))
			}
		})
	}
}

func fmtOptional(s *string) string {
	if s == nil {
		return "absent"
	}
	return fmt.Sprintf("%q", *s)
}
