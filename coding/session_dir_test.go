package coding

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// pi SessionManager.create(cwd, sessionDir): the session file goes to the
// named directory, outside the agent directory, and a listing of that
// directory finds it with the header's cwd.
func TestStartSessionInWritesTheSessionToTheNamedDirectory(t *testing.T) {
	cwd := t.TempDir()
	dir := filepath.Join(t.TempDir(), "users", "a", "sessions")
	rec, err := StartSessionIn(dir, cwd, &ai.Model{ID: "m", Provider: "p"})
	if err != nil {
		t.Fatal(err)
	}
	rec.RecordMessage(ai.NewUserText("question", 1))
	rec.RecordMessage(&ai.AssistantMessage{Content: ai.ContentList{ai.TextContent{Text: "answer"}}, StopReason: ai.StopStop, Timestamp: 2})
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	if got := filepath.Dir(rec.Path()); got != dir {
		t.Fatalf("session file in %s, want %s", got, dir)
	}
	sessions := ListSessions(cwd, dir)
	if len(sessions) != 1 || sessions[0].Path != rec.Path() {
		t.Fatalf("listing = %+v", sessions)
	}
	messages, err := LoadSessionMessages(rec.Path())
	if err != nil || len(messages) != 2 {
		t.Fatalf("messages = %d, %v", len(messages), err)
	}
	if def, err := StartSessionIn("", cwd, nil); err != nil || filepath.Dir(def.Path()) != DefaultSessionDir(cwd) {
		t.Fatalf("empty sessionDir: %v, %v", def, err)
	}
}

// Listing, finding and continuing read the directory as creating does.
func TestSessionDirIsReadAlikeEverywhere(t *testing.T) {
	cwd, dir := t.TempDir(), t.TempDir()
	spellings := []string{dir, fileURL(dir)}
	if runtime.GOOS == "windows" {
		spellings = append(spellings, "/"+strings.ToLower(dir[:1])+filepath.ToSlash(dir[2:]))
	}
	rec, err := StartSessionIn(spellings[len(spellings)-1], cwd, &ai.Model{ID: "m", Provider: "p"})
	if err != nil {
		t.Fatal(err)
	}
	rec.RecordMessage(ai.NewUserText("question", 1))
	rec.RecordMessage(&ai.AssistantMessage{Content: ai.ContentList{ai.TextContent{Text: "answer"}}, StopReason: ai.StopStop, Timestamp: 2})
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	for _, spelling := range spellings {
		sessions := ListSessions(cwd, spelling)
		if len(sessions) != 1 || sessions[0].Path != rec.Path() {
			t.Fatalf("%s: listing = %+v", spelling, sessions)
		}
		if latest, ok := LatestSession(cwd, spelling); !ok || latest.Path != rec.Path() {
			t.Errorf("%s: latest = %+v, %v", spelling, latest, ok)
		}
		if path, ok := FindSessionByID(cwd, sessions[0].ID, spelling); !ok || path != rec.Path() {
			t.Errorf("%s: by id = %q, %v", spelling, path, ok)
		}
	}
	if got := ListSessions(cwd, "file://%zz"); got != nil {
		t.Errorf("a malformed URL lists %+v", got)
	}
}
