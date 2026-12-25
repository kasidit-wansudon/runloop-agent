package connector

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestFiles(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	if out, err := (&ListFiles{Root: root}).Execute(ctx, nil); err != nil || out != "The directory is empty." {
		t.Errorf("empty list: %q, %v", out, err)
	}
	if _, err := (&WriteFile{Root: root}).Execute(ctx, map[string]any{"path": "a/b.txt", "content": "hello"}); err != nil {
		t.Fatal(err)
	}
	if out, err := (&ReadFile{Root: root}).Execute(ctx, map[string]any{"path": "a/b.txt"}); err != nil || out != "hello" {
		t.Errorf("read: %q, %v", out, err)
	}
	if out, err := (&ListFiles{Root: root}).Execute(ctx, map[string]any{"path": "a"}); err != nil || out != "a/b.txt\t5\n" {
		t.Errorf("list: %q, %v", out, err)
	}
	_, err := (&ReadFile{Root: root}).Execute(ctx, map[string]any{"path": "missing.txt"})
	if err == nil || strings.Contains(err.Error(), root) {
		t.Errorf("the error shows the path of the server: %v", err)
	}
	if _, err := (&ReadFile{Root: root}).Execute(ctx, map[string]any{"path": "a"}); err == nil {
		t.Error("a directory is not a file")
	}
}

// Several runs work in one workspace at the same time.
func TestWriteFileIsAllOrNothing(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	texts := []string{strings.Repeat("A", 200_000), strings.Repeat("b", 1000)}
	write := func(content string) {
		if _, err := (&WriteFile{Root: root}).Execute(ctx, map[string]any{"path": "r.md", "content": content}); err != nil {
			t.Error(err)
		}
	}
	write(texts[0])
	var writers sync.WaitGroup
	for _, content := range texts {
		writers.Add(1)
		go func(content string) {
			defer writers.Done()
			for i := 0; i < 300; i++ {
				write(content)
			}
		}(content)
	}
	ended := make(chan struct{})
	go func() { writers.Wait(); close(ended) }()
	for running := true; running; {
		select {
		case <-ended:
			running = false
		default:
		}
		got, err := (&ReadFile{Root: root}).Execute(ctx, map[string]any{"path": "r.md"})
		if err != nil || got != texts[0] && got != texts[1] {
			t.Fatalf("%d bytes, neither of the two texts, %v", len(got), err)
		}
	}
	if entries, _ := os.ReadDir(root); len(entries) != 1 {
		t.Errorf("%d files are left", len(entries))
	}
}

func TestWriteFileKeepsTheMode(t *testing.T) {
	root := t.TempDir()
	for name, mode := range map[string]os.FileMode{"script.sh": 0o755, "locked": 0o444, tempFile + "left-by-a-crash": 0o644} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	if _, err := (&WriteFile{Root: root}).Execute(ctx, map[string]any{"path": "script.sh", "content": "new"}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "script.sh")); err != nil || info.Mode().Perm() != 0o755 || info.Size() != 3 {
		t.Errorf("%v, %v", info, err)
	}
	if os.Getuid() != 0 { // root may write everything
		if _, err := (&WriteFile{Root: root}).Execute(ctx, map[string]any{"path": "locked", "content": "new"}); err == nil {
			t.Error("a write-protected file was replaced")
		}
	}
	if out, err := (&ListFiles{Root: root}).Execute(ctx, nil); err != nil || out != "locked\t3\nscript.sh\t3\n" {
		t.Errorf("list: %q, %v", out, err)
	}
}

func TestFilesStayInTheWorkspace(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for name, target := range map[string]string{"dir": outside, "file": secret, "new": filepath.Join(outside, "new.txt")} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Skip("no symbolic links here:", err)
		}
	}
	ctx := context.Background()
	for _, path := range []string{"../secret.txt", secret, "a/../../secret.txt", "dir/secret.txt", "file", "new", "dir/new.txt"} {
		if out, err := (&ReadFile{Root: root}).Execute(ctx, map[string]any{"path": path}); err == nil {
			t.Errorf("read %s: %q", path, out)
		}
		if _, err := (&WriteFile{Root: root}).Execute(ctx, map[string]any{"path": path, "content": "x"}); err == nil {
			t.Errorf("wrote %s", path)
		}
	}
	if out, err := (&ListFiles{Root: root}).Execute(ctx, nil); err != nil || strings.Contains(out, "secret") {
		t.Errorf("list: %q, %v", out, err)
	}
	if data, _ := os.ReadFile(secret); string(data) != "secret" {
		t.Error("the file outside was changed")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Error("a file outside was created")
	}
}

func TestFilesNeedAWorkspace(t *testing.T) {
	for _, tool := range []Connector{&ListFiles{}, &ReadFile{}, &WriteFile{}} {
		if tool.Ready() == nil {
			t.Errorf("%s is ready without a workspace", tool.ID())
		}
		if _, err := tool.Execute(context.Background(), map[string]any{"path": "x", "content": "x"}); err == nil {
			t.Errorf("%s works without a workspace", tool.ID())
		}
	}
}
