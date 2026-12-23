package ai

import "math"

// Ported from pi packages/ai/src/api/simple-options.ts (upstream 09f10595).
// pi's buildBaseOptions sets the base maxTokens to
// clampMaxTokensToContext(model, context, options?.maxTokens ?? model.maxTokens).
// The Go port has no single buildBaseOptions — each provider's StreamSimple
// copies StreamOptions directly — so the providers call ClampMaxTokensToContext
// and SimpleMaxTokensDefault to reproduce the same maxTokens.

const (
	contextSafetyTokens = 4096
	// OpenRouter counts the input with its own tokenizer and rejects input +
	// max_tokens above the window before routing. It counted prose up to 12%
	// above the provider's count (pi 0a4fad548, #10497).
	contextSafetyPercent = 15
	// The 15% margin is kept only while it leaves at least this much output.
	// Otherwise (a nearly full large window, or any small one) only the fixed
	// margin is kept, and the output is capped at this size.
	minOutputWithRatioMargin = 32768
	minMaxTokens             = 1
)

// ClampMaxTokensToContext caps maxTokens to what fits in the model's context
// window, leaving room for the input being counted higher than estimated: pi's
// clampMaxTokensToContext. Models with no known context window only get the
// MIN_MAX_TOKENS floor applied.
func ClampMaxTokensToContext(model *Model, context TranscriptContext, maxTokens int) int {
	if model.ContextWindow <= 0 {
		return max(minMaxTokens, maxTokens)
	}
	input := estimateContextTokens(context.Messages).Tokens
	// pi: Math.ceil(input * 0.15), whose product is a double.
	margin := max(contextSafetyTokens, int(math.Ceil(float64(input)*(contextSafetyPercent/100.0))))
	room := model.ContextWindow - input - margin
	if room < minOutputWithRatioMargin {
		room = min(minOutputWithRatioMargin, model.ContextWindow-input-contextSafetyTokens)
	}
	return min(maxTokens, max(minMaxTokens, room))
}

// SimpleMaxTokensDefault returns the maxTokens that pi's buildBaseOptions feeds
// into the clamp: the caller's explicit maxTokens when set, else model.maxTokens
// (pi: options?.maxTokens ?? model.maxTokens). opts.MaxTokens is treated as
// "set" only when non-nil, matching pi's `??`.
func SimpleMaxTokensDefault(model *Model, opts *SimpleStreamOptions) int {
	if opts != nil && opts.MaxTokens != nil {
		return *opts.MaxTokens
	}
	return model.MaxTokens
}
