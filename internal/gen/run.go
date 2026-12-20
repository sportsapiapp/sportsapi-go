package gen

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
)

// Run generates from specPath into dir. With check it writes nothing and returns the files
// that differ (or should not exist); otherwise it writes them and removes stale *_gen.go files.
func Run(specPath, dir string, check bool) ([]string, error) {
	spec, err := os.ReadFile(specPath)
	if err != nil {
		return nil, err
	}
	lockJSON, err := os.ReadFile(filepath.Join(dir, LockFile))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	files, err := Generate(spec, lockJSON)
	if err != nil {
		return nil, err
	}
	var stale []string
	existing, err := filepath.Glob(filepath.Join(dir, "*_gen.go"))
	if err != nil {
		return nil, err
	}
	for _, path := range existing {
		if _, ok := files[filepath.Base(path)]; !ok {
			stale = append(stale, filepath.Base(path))
			if !check {
				if err := os.Remove(path); err != nil {
					return nil, err
				}
			}
		}
	}
	for name, b := range files {
		path := filepath.Join(dir, name)
		old, err := os.ReadFile(path)
		if err == nil && bytes.Equal(old, b) {
			continue
		}
		stale = append(stale, name)
		if !check {
			if err := os.WriteFile(path, b, 0o644); err != nil { //nolint:gosec // generated source files are world-readable like any source
				return nil, err
			}
		}
	}
	sort.Strings(stale)
	return stale, nil
}
