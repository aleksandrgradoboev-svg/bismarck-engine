package ai

import "sync"

// Port of pi packages/ai/src/session-resources.ts: state the providers keep per
// session, freed when the caller ends the session.

var sessionResources struct {
	mu       sync.Mutex
	cleanups []func(sessionID string)
}

// RegisterSessionResourceCleanup adds a function that frees what a provider
// keeps for a session, or for every session when sessionID is empty.
func RegisterSessionResourceCleanup(cleanup func(sessionID string)) {
	sessionResources.mu.Lock()
	defer sessionResources.mu.Unlock()
	sessionResources.cleanups = append(sessionResources.cleanups, cleanup)
}

// CleanupSessionResources frees what the providers keep for a session that has
// ended, or for every session when sessionID is empty. Calling it is optional:
// each provider bounds what it keeps.
func CleanupSessionResources(sessionID string) {
	sessionResources.mu.Lock()
	cleanups := sessionResources.cleanups[:len(sessionResources.cleanups):len(sessionResources.cleanups)]
	sessionResources.mu.Unlock()
	for _, cleanup := range cleanups {
		cleanup(sessionID)
	}
}
