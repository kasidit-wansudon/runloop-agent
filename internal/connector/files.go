package connector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// The file tools work in one directory, the workspace. Paths that leave it
// and symbolic links are refused.

const maxListed = 500

var errNoWorkspace = errors.New("no workspace directory (set WORKSPACE or --workspace)")

func ready(root string) error {
	if root == "" {
		return errNoWorkspace
	}
	return nil
}

// inWorkspace returns the full path of a file in the workspace.
func inWorkspace(root, name string) (string, error) {
	if root == "" {
		return "", errNoWorkspace
	}
	name = filepath.Clean(filepath.FromSlash(name))
	if !filepath.IsLocal(name) {
		return "", fmt.Errorf("%q is outside of the workspace", name)
	}
	path := root
	for _, part := range strings.Split(name, string(filepath.Separator)) {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			break // the rest does not exist yet, so it cannot be a link
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("%q is a symbolic link, links are not followed", name)
		}
	}
	return filepath.Join(root, name), nil
}

// ListFiles lists the workspace.
type ListFiles struct{ Root string }

// ID implements Connector.
func (c *ListFiles) ID() string { return "list_files" }

// Description implements Connector.
func (c *ListFiles) Description() string {
	return "List the files of the workspace with their size in bytes."
}

// InputSchema implements Connector.
func (c *ListFiles) InputSchema() map[string]any {
	return object(nil, map[string]any{"path": property("string", "Directory in the workspace, default is all of it")})
}

// SideEffect implements Connector.
func (c *ListFiles) SideEffect(map[string]any) bool { return false }

// Ready implements Connector.
func (c *ListFiles) Ready() error { return ready(c.Root) }

// Execute implements Connector.
func (c *ListFiles) Execute(ctx context.Context, input map[string]any) (string, error) {
	start, err := inWorkspace(c.Root, text(input, "path"))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	listed := 0
	err = filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), tempFile) {
			return ctx.Err()
		}
		if listed == maxListed {
			fmt.Fprintf(&out, "... only the first %d files are listed\n", maxListed)
			return fs.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name, err := filepath.Rel(c.Root, path)
		if err != nil {
			return err
		}
		listed++
		fmt.Fprintf(&out, "%s\t%d\n", filepath.ToSlash(name), info.Size())
		return ctx.Err()
	})
	if err != nil {
		return "", shortPath(c.Root, err)
	}
	if listed == 0 {
		return "The directory is empty.", nil
	}
	return out.String(), nil
}

// ReadFile reads a file of the workspace.
type ReadFile struct{ Root string }

// ID implements Connector.
func (c *ReadFile) ID() string { return "read_file" }

// Description implements Connector.
func (c *ReadFile) Description() string { return "Return the content of a text file of the workspace." }

// InputSchema implements Connector.
func (c *ReadFile) InputSchema() map[string]any {
	return object([]string{"path"}, map[string]any{"path": property("string", "File in the workspace")})
}

// SideEffect implements Connector.
func (c *ReadFile) SideEffect(map[string]any) bool { return false }

// Ready implements Connector.
func (c *ReadFile) Ready() error { return ready(c.Root) }

// Execute implements Connector.
func (c *ReadFile) Execute(_ context.Context, input map[string]any) (string, error) {
	path, err := inWorkspace(c.Root, text(input, "path"))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", shortPath(c.Root, err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("this is not a file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", shortPath(c.Root, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBody))
	if err != nil {
		return "", shortPath(c.Root, err)
	}
	return string(data), nil
}

// WriteFile writes a file of the workspace.
type WriteFile struct{ Root string }

// ID implements Connector.
func (c *WriteFile) ID() string { return "write_file" }

// Description implements Connector.
func (c *WriteFile) Description() string {
	return "Write a text file in the workspace. An existing file is replaced."
}

// InputSchema implements Connector.
func (c *WriteFile) InputSchema() map[string]any {
	return object([]string{"path", "content"}, map[string]any{
		"path":    property("string", "File in the workspace"),
		"content": property("string", "The complete new content"),
	})
}

// SideEffect implements Connector.
func (c *WriteFile) SideEffect(map[string]any) bool { return true }

// Ready implements Connector.
func (c *WriteFile) Ready() error { return ready(c.Root) }

// Execute implements Connector.
func (c *WriteFile) Execute(_ context.Context, input map[string]any) (string, error) {
	path, err := inWorkspace(c.Root, text(input, "path"))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", shortPath(c.Root, err)
	}
	content := text(input, "content")
	if err := replaceFile(path, content); err != nil {
		return "", shortPath(c.Root, err)
	}
	return fmt.Sprintf("Wrote %d bytes to %s", len(content), text(input, "path")), nil
}

const tempFile = ".runloop-tmp-" // start of the names, list_files hides them

// replaceFile writes a file completely or not at all. Several runs work in
// one workspace: nobody may read half a file or mix two texts.
func replaceFile(path, content string) error {
	mode := fs.FileMode(0) // of the file that is replaced
	info, err := os.Lstat(path)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return errors.New("this is not a file")
	case err == nil:
		mode = info.Mode().Perm()
		// The rename below would also replace a file that is write-protected.
		old, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		if err := old.Close(); err != nil {
			return err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	temp := filepath.Join(filepath.Dir(path), tempFile+uuid.NewString())
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp) }() // nothing to remove after the rename
	_, err = f.WriteString(content)
	if err == nil && mode != 0 {
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// shortPath keeps the directories of the server out of the conversation.
func shortPath(root string, err error) error {
	return errors.New(strings.ReplaceAll(err.Error(), root+string(filepath.Separator), ""))
}
