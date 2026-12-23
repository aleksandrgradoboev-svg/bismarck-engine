package coding

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
)

// WriteOutputFile writes data to a new output file and returns its path (pi
// utils/output-files.ts writeOutputFile). Output files are what the model may
// use of output it was not shown in full — the full text of truncated tool
// output, binary MCP resources, images shown by codemode scripts. They go to
// the OS temp directory as <prefix>-<16 hex digits><extension>; extension
// includes the dot. Output can carry private data, so only the user may read
// them, and the file is created exclusively, never following a link someone
// else placed at the path.
func WriteOutputFile(prefix, extension string, data []byte) (string, error) {
	path, f, err := createOutputFile(prefix, extension)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", err
	}
	return path, f.Close()
}

// createOutputFile opens a new output file on the same terms as
// WriteOutputFile.
func createOutputFile(prefix, extension string) (string, *os.File, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", nil, err
	}
	path := filepath.Join(os.TempDir(), prefix+"-"+hex.EncodeToString(b[:])+extension)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	return path, f, err
}

// outputFile is an output file written while output streams in (pi
// OutputFileStream, 943a99e3, #10585). A failure to open, write or close it (a
// full disk, a quota, an unwritable temp directory) drops the file instead of
// failing its writer: a partial file would pass for the full output. result
// says where the file is or why there is none.
type outputFile struct {
	path string
	f    *os.File // nil once closed or failed
	err  error    // the first failure
}

// openOutputFile opens a new output file for streamed output. When it cannot
// be created, whatever is at the path is not ours and stays.
func openOutputFile(prefix, extension string) *outputFile {
	path, f, err := createOutputFile(prefix, extension)
	if err != nil {
		return &outputFile{err: err}
	}
	return &outputFile{path: path, f: f}
}

// write appends data, unless the file failed or was closed.
func (o *outputFile) write(data []byte) {
	if o.f == nil {
		return
	}
	if _, err := o.f.Write(data); err != nil {
		o.f.Close() // before the removal: Windows keeps an open file
		o.fail(err)
	}
}

// close closes the file, which can still fail: quota and network file systems
// may report a lost write only then.
func (o *outputFile) close() {
	if o.f == nil {
		return
	}
	if err := o.f.Close(); err != nil {
		o.fail(err)
		return
	}
	o.f = nil
}

func (o *outputFile) fail(err error) {
	o.f, o.err = nil, err
	os.Remove(o.path)
	o.path = ""
}

// result is the file's path, or why the output could not be saved; one of the
// two is empty. The file is complete only after close.
func (o *outputFile) result() (path, failure string) {
	if o.err != nil {
		return "", o.err.Error()
	}
	return o.path, ""
}
