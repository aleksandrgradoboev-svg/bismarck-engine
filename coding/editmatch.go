package coding

import "github.com/aleksandrgradoboev-svg/bismarck-engine/internal/editmatch"

// The edit tool's matching lives in internal/editmatch, shared with the
// durable edit tool; these are its names in this package.

type editEntry = editmatch.Edit

func normalizeForFuzzyMatch(text string) string { return editmatch.NormalizeForFuzzyMatch(text) }

func normalizeToLF(s string) string { return editmatch.NormalizeToLF(s) }
