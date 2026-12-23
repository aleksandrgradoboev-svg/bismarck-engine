package realpath

import (
	"io/fs"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func of(path string) (string, error) {
	fail := func(err error) (string, error) {
		return "", &fs.PathError{Op: "realpath", Path: path, Err: err}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fail(err)
	}
	name, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return fail(err)
	}
	const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	handle, err := windows.CreateFile(name, 0, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fail(err)
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			// Some file systems (RAM disks) have no answer.
			return filepath.EvalSymlinks(path)
		}
		if int(n) < len(buf) {
			break
		}
		buf = make([]uint16, n+1)
	}
	if final, ok := ordinary(windows.UTF16ToString(buf)); ok {
		return final, nil
	}
	return filepath.EvalSymlinks(path)
}

// ordinary is a path of the \\?\ namespace as programs write it. One without a
// drive or a share has no such form: a folder mounted into a container is
// \\?\ContainerMappedDirectories\....
func ordinary(final string) (string, bool) {
	if share, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
		return `\\` + share, true
	}
	final = strings.TrimPrefix(final, `\\?\`)
	return final, len(final) > 2 && final[1] == ':'
}
