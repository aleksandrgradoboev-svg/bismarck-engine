package providers

import (
	"encoding/json"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// compat.promptCacheKeyMode (pi 0f4d5e960, #9442), the cases of pi's
// openai-completions-prompt-cache.test.ts and
// openai-responses-prompt-cache.test.ts that it added.

func completionsCacheFields(t *testing.T, compat string, retention ai.CacheRetention, session string) (any, any) {
	t.Helper()
	model := openAIModel(func(m *ai.Model) {
		m.BaseURL = "https://proxy.example.com/v1"
		if compat != "" {
			m.Compat = json.RawMessage(compat)
		}
	})
	body := mustBuildOpenAIParams(t, model, baseReq(),
		&OpenAIOptions{StreamOptions: ai.StreamOptions{SessionID: session, CacheRetention: retention}})
	return body["prompt_cache_key"], body["prompt_cache_retention"]
}

func TestCompletionsPromptCacheKeyModeLikePi(t *testing.T) {
	t.Setenv("PI_CACHE_RETENTION", "")
	// An opted-in proxy gets a stable key per session, with any retention, and
	// no retention field without supportsLongCacheRetention.
	for _, retention := range []ai.CacheRetention{"", ai.CacheShort, ai.CacheLong} {
		compat := `{"promptCacheKeyMode":"enabled","supportsLongCacheRetention":false}`
		key, ret := completionsCacheFields(t, compat, retention, "session-proxy")
		other, _ := completionsCacheFields(t, compat, retention, "other-session")
		if key != "session-proxy" || other != "other-session" || ret != nil {
			t.Errorf("enabled, retention %q: key %v / %v, retention %v; pi session-proxy / other-session, none", retention, key, other, ret)
		}
	}
	// Absent or auto: a proxy keeps the old rule, the key only with long retention.
	for _, compat := range []string{"", `{"promptCacheKeyMode":"auto"}`} {
		short, _ := completionsCacheFields(t, compat, "", "session-proxy")
		long, ret := completionsCacheFields(t, compat, ai.CacheLong, "session-proxy")
		if short != nil || long != "session-proxy" || ret != "24h" {
			t.Errorf("compat %q: short key %v, long key %v retention %v; pi none, session-proxy 24h", compat, short, long, ret)
		}
	}
	// cacheRetention none wins over enabled, even with PI_CACHE_RETENTION long.
	t.Run("none over enabled", func(t *testing.T) {
		t.Setenv("PI_CACHE_RETENTION", "long")
		key, ret := completionsCacheFields(t, `{"promptCacheKeyMode":"enabled"}`, ai.CacheNone, "session-proxy")
		if key != nil || ret != nil {
			t.Errorf("key %v, retention %v; pi none", key, ret)
		}
	})
	// Disabled drops the key on api.openai.com too, and leaves retention alone.
	for _, retention := range []ai.CacheRetention{ai.CacheShort, ai.CacheLong} {
		model := openAIModel(func(m *ai.Model) { m.Compat = json.RawMessage(`{"promptCacheKeyMode":"disabled"}`) })
		body := mustBuildOpenAIParams(t, model, baseReq(),
			&OpenAIOptions{StreamOptions: ai.StreamOptions{SessionID: "session-disabled", CacheRetention: retention}})
		var want any
		if retention == ai.CacheLong {
			want = "24h"
		}
		if has(body, "prompt_cache_key") || body["prompt_cache_retention"] != want {
			t.Errorf("disabled, %s: key %v, retention %v; pi none, %v", retention, body["prompt_cache_key"], body["prompt_cache_retention"], want)
		}
	}
	key, ret := completionsCacheFields(t, `{"promptCacheKeyMode":"disabled","supportsLongCacheRetention":true}`, ai.CacheLong, "session-proxy")
	if key != nil || ret != "24h" {
		t.Errorf("disabled proxy with long retention: key %v, retention %v; pi none, 24h", key, ret)
	}
}

func TestResponsesPromptCacheKeyModeLikePi(t *testing.T) {
	t.Setenv("PI_CACHE_RETENTION", "")
	for _, tc := range []struct {
		mode      string
		retention ai.CacheRetention
		want      any
	}{
		{"", ai.CacheShort, "session-123"},
		{"enabled", ai.CacheShort, "session-123"},
		{"disabled", ai.CacheShort, nil},
		{"enabled", ai.CacheNone, nil},
	} {
		model := &ai.Model{ID: "gpt-5", Api: ai.APIOpenAIResponses, Provider: "openai", BaseURL: "https://api.openai.com/v1", MaxTokens: 100}
		if tc.mode != "" {
			model.Compat = json.RawMessage(`{"promptCacheKeyMode":"` + tc.mode + `"}`)
		}
		params, err := buildResponsesParams(model, ai.NormalizeContext(ai.Context{Messages: []ai.Message{ai.NewUserText("hi", 1)}}),
			&OpenAIResponsesOptions{StreamOptions: ai.StreamOptions{SessionID: "session-123", CacheRetention: tc.retention}})
		if err != nil {
			t.Fatal(err)
		}
		if params["prompt_cache_key"] != tc.want {
			t.Errorf("mode %q, retention %s: prompt_cache_key %v, pi %v", tc.mode, tc.retention, params["prompt_cache_key"], tc.want)
		}
	}
}
