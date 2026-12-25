// Package store keeps agents and runs as JSON files in a directory.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Dir is a directory with one subdirectory for each kind of record. A Dir
// with an empty path keeps nothing.
type Dir struct{ path string }

// Open creates the directory if needed.
func Open(path string) (*Dir, error) {
	if path != "" {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, err
		}
	}
	return &Dir{path: path}, nil
}

func (d *Dir) file(kind, id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\`) || strings.HasPrefix(id, ".") {
		return "", fmt.Errorf("store: %q is not a valid id", id)
	}
	return filepath.Join(d.path, kind, id+".json"), nil
}

// Save writes a record. The file is complete or it is the old one, also when
// the machine stops in the middle.
func (d *Dir) Save(kind, id string, v any) error {
	if d.path == "" {
		return nil
	}
	name, err := d.file(kind, id)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(name), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // nothing to remove after the rename
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}

// Delete removes a record. A missing record is not an error.
func (d *Dir) Delete(kind, id string) error {
	if d.path == "" {
		return nil
	}
	name, err := d.file(kind, id)
	if err != nil {
		return err
	}
	if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Load calls add with every record of a kind.
func (d *Dir) Load(kind string, add func(data []byte) error) error {
	if d.path == "" {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(d.path, kind))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := filepath.Join(d.path, kind, e.Name())
		data, err := os.ReadFile(name)
		if err == nil {
			err = add(data)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}
