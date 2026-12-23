package coding

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// accumulatorSnapshot is what the oracle records of a display snapshot.
type accumulatorSnapshot struct {
	Content         string `json:"content"`
	Truncated       bool   `json:"truncated"`
	TruncatedBy     string `json:"truncatedBy"` // pi's null is ""
	TotalLines      int    `json:"totalLines"`
	TotalBytes      int    `json:"totalBytes"`
	OutputLines     int    `json:"outputLines"`
	OutputBytes     int    `json:"outputBytes"`
	LastLinePartial bool   `json:"lastLinePartial"`
	TempFile        bool   `json:"tempFile"`
	// TempFileBeforeFinish is whether a snapshot that does not persist names
	// a temp file before finish: the accumulator opens one as soon as the raw
	// bytes, the decoded bytes or the lines pass its limits.
	TempFileBeforeFinish bool `json:"tempFileBeforeFinish"`
}

// fullOutputRow is one row of testdata/fulloutput: what pi's OutputAccumulator
// made of the row's chunks (capture.mts).
type fullOutputRow struct {
	Name     string              `json:"name"`
	Chunks   []string            `json:"chunks"`
	MaxLines int                 `json:"maxLines"`
	MaxBytes int                 `json:"maxBytes"`
	ReadMax  int                 `json:"readMax"`
	Snapshot accumulatorSnapshot `json:"snapshot"`
	Full     struct {
		Content   string `json:"content"`
		Truncated bool   `json:"truncated"`
	} `json:"full"`
}

func loadFullOutputCapture(t *testing.T) (sha string, rows []fullOutputRow) {
	t.Helper()
	data, err := os.ReadFile("testdata/fulloutput/fulloutput-bd6ea5c9.json")
	if err != nil {
		t.Fatal(err)
	}
	var capture struct {
		SHA  string          `json:"sha"`
		Rows []fullOutputRow `json:"rows"`
	}
	if err := json.Unmarshal(data, &capture); err != nil {
		t.Fatal(err)
	}
	if len(capture.Rows) < 18 {
		t.Fatalf("only %d rows in the capture", len(capture.Rows))
	}
	return capture.SHA, capture.Rows
}

// replayRow appends a row's chunks to a fresh accumulator with the row's limits.
func replayRow(t *testing.T, row fullOutputRow) *outputAccumulator {
	t.Helper()
	acc := newOutputAccumulator(row.MaxLines, row.MaxBytes, "pi-capture")
	for _, chunk := range row.Chunks {
		b, err := hex.DecodeString(chunk)
		if err != nil {
			t.Fatal(err)
		}
		acc.append(b)
	}
	return acc
}

// TestOutputAccumulatorSnapshotMatchesPi replays each row's display snapshot,
// the text and truncation the model sees. pi decodes the stream with a
// TextDecoder as it arrives, so a byte-order mark before the first character
// is dropped, invalid bytes become U+FFFD per maximal subpart, and the limits
// count the decoded text's bytes, with the raw bytes also opening the temp
// file.
func TestOutputAccumulatorSnapshotMatchesPi(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	sha, rows := loadFullOutputCapture(t)
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			acc := replayRow(t, row)
			tempFileBeforeFinish := acc.snapshot(false).fullOutputPath != ""
			acc.finish()
			snap := acc.snapshot(true)
			acc.closeTempFile()
			tr := snap.truncation
			got := accumulatorSnapshot{
				Content: snap.content, Truncated: tr.Truncated, TruncatedBy: tr.TruncatedBy,
				TotalLines: tr.TotalLines, TotalBytes: tr.TotalBytes,
				OutputLines: tr.OutputLines, OutputBytes: tr.OutputBytes, LastLinePartial: tr.LastLinePartial,
				TempFile: snap.fullOutputPath != "", TempFileBeforeFinish: tempFileBeforeFinish,
			}
			if got != row.Snapshot {
				t.Errorf("snapshot = %+v\n     pi at %s %+v", got, sha, row.Snapshot)
			}
		})
	}
}

// TestOutputAccumulatorReadFullOutputMatchesPi replays each row as bash.ts
// runs the accumulator: append, finish, snapshot (persistIfTruncated), close
// the temp file, then readFullOutput (upstream 1ff5b6fdd).
func TestOutputAccumulatorReadFullOutputMatchesPi(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	sha, rows := loadFullOutputCapture(t)
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			acc := replayRow(t, row)
			acc.finish()
			acc.snapshot(true)
			acc.closeTempFile()
			content, truncated, err := acc.readFullOutput(row.ReadMax)
			if err != nil {
				t.Fatal(err)
			}
			if content != row.Full.Content || truncated != row.Full.Truncated {
				t.Errorf("readFullOutput(%d) = (%+q, %t), pi at %s (%+q, %t)", row.ReadMax, content, truncated, sha, row.Full.Content, row.Full.Truncated)
			}
		})
	}
}
