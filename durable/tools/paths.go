package tools

import (
	"context"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/durable/env"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/pathspell"
)

// How the file tools turn a model's path into the file they touch: writes
// take the path as written; reads try it first, then the spellings a model
// commonly gets wrong (macOS screenshot and accent forms, Unicode spaces
// typed as plain ones or the reverse).

// toolPath is a file a tool works on: the spelling that names it (the path as
// written, or one varied from it) and its place.
type toolPath struct{ spelling, absolute string }

// resolveWriteToolPath is path placed in the environment exactly as written:
// what write creates or replaces.
func resolveWriteToolPath(ctx context.Context, e env.ExecutionEnv, path string) (string, error) {
	return e.AbsolutePath(ctx, path)
}

// resolveReadToolPath is the existing file path names, for tools that need
// one: the first of its spellings that exists. Only the given spelling is
// varied, never the working folder or home folder it is placed in, and each
// is placed only once the ones before it named nothing. Without a match, or
// for a path with no other spelling (which is not looked up: opening it
// reports what is wrong), it is the path as written.
func resolveReadToolPath(ctx context.Context, e env.ExecutionEnv, path string) (toolPath, error) {
	absolute, err := resolveWriteToolPath(ctx, e, path)
	if err != nil {
		return toolPath{}, err
	}
	written := toolPath{spelling: path, absolute: absolute}
	seen := map[string]bool{path: true}
	var others []string
	for _, spelling := range spellings(path) {
		if !seen[spelling] {
			seen[spelling] = true
			others = append(others, spelling)
		}
	}
	if len(others) == 0 {
		return written, nil
	}
	if exists, err := e.Exists(ctx, absolute); err != nil || exists {
		return written, err
	}
	tried := map[string]bool{absolute: true}
	for _, spelling := range others {
		absolute, err := resolveWriteToolPath(ctx, e, spelling)
		if err != nil {
			return toolPath{}, err
		}
		if tried[absolute] {
			continue
		}
		tried[absolute] = true
		if exists, err := e.Exists(ctx, absolute); err != nil || exists {
			return toolPath{spelling: spelling, absolute: absolute}, err
		}
	}
	return written, nil
}

// spellings is path's spellings in the order tried, after path itself. The
// changed forms of a file:// URL are URLs, so the environment still places
// each; a malformed one is an ordinary path, as the environment keeps it.
func spellings(path string) []string {
	if pathspell.IsFileURL(path) {
		if forms, err := pathspell.URLForms(path); err == nil {
			return forms
		}
	}
	return pathspell.Forms(path)
}
