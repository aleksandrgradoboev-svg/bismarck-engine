package codemode

import (
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// How code mode names tools: the identifiers scripts use, and how the names
// scripts write match tool names (pi's names.ts).

// Identifier is the identifier a script uses for a tool: characters that are
// not valid in a JavaScript identifier become `_`. "mcp__docs__search" stays as
// is, "my-tool" becomes "my_tool". Characters are counted as code points, as
// pi's for-of loop does, so one non-ASCII character becomes one `_`.
func Identifier(name string) string {
	id := make([]byte, 0, len(name))
	for _, r := range name {
		valid := r == '_' || r == '$' || ('A' <= r && r <= 'Z') || ('a' <= r && r <= 'z') ||
			(len(id) > 0 && '0' <= r && r <= '9')
		if valid {
			id = append(id, byte(r))
		} else {
			id = append(id, '_')
		}
	}
	if len(id) == 0 {
		return "_"
	}
	return string(id)
}

// ComparableName is a name as code mode compares the names scripts write:
// lowercase, without punctuation. "Delete-File", "delete_file" and
// "deleteFile" compare equal. The prelude compares members the same way.
func ComparableName(name string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, jstext.ToLower(name))
}

// FindToolNamed is the tool wanted names among tools, whose names nameOf
// gives: the one of that exact name, else the only one equal to it as a
// ComparableName. Unlike pi's, a name without any ASCII letter or digit, whose
// comparable name is empty, matches only exactly: all such names would
// otherwise compare equal.
func FindToolNamed[T any](tools []T, nameOf func(T) string, wanted string) (tool T, ok bool) {
	for _, t := range tools {
		if nameOf(t) == wanted {
			return t, true
		}
	}
	comparable := ComparableName(wanted)
	if comparable == "" {
		return tool, false
	}
	var found T
	matches := 0
	for _, t := range tools {
		if ComparableName(nameOf(t)) == comparable {
			found = t
			matches++
		}
	}
	if matches != 1 {
		return tool, false
	}
	return found, true
}

// PendingNamespaceOf is the pending namespace a call's name is under: the
// longest of namespaces that name starts with, followed by "__". The sandbox
// calls a pending namespace's tool by that namespace's name and the rest as
// the script wrote it.
func PendingNamespaceOf(name string, namespaces []string) (namespace string, ok bool) {
	for _, candidate := range namespaces {
		if strings.HasPrefix(name, candidate+"__") && (!ok || len(candidate) > len(namespace)) {
			namespace, ok = candidate, true
		}
	}
	return namespace, ok
}
