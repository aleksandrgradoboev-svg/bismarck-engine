// Package realpath resolves a path to the file it names, as Node's realpath
// does.
package realpath

// Of is path with every link resolved: symbolic links, and on Windows also
// junctions, which filepath.EvalSymlinks leaves alone, with the names cased as
// on disk. The path must exist.
func Of(path string) (string, error) { return of(path) }
