package realpath

import "testing"

func TestOrdinary(t *testing.T) {
	for final, want := range map[string]string{
		`\\?\C:\a\b.txt`:           `C:\a\b.txt`,
		`\\?\C:\`:                  `C:\`,
		`\\?\UNC\host\share\a.txt`: `\\host\share\a.txt`,
		`\\?\ContainerMappedDirectories\0A1B\a.txt`: "",
	} {
		got, ok := ordinary(final)
		if ok != (want != "") || (ok && got != want) {
			t.Errorf("%s: %q, %v", final, got, ok)
		}
	}
}
