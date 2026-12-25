package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"old", "new"} {
		if err := d.Save("runs", "a", v); err != nil {
			t.Fatal(err)
		}
	}
	// Left over from a crash in the middle of Save.
	if err := os.WriteFile(filepath.Join(path, "runs", ".tmp-1"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func() (all []string) {
		err := d.Load("runs", func(data []byte) error {
			var v string
			err := json.Unmarshal(data, &v)
			all = append(all, v)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	if got := load(); len(got) != 1 || got[0] != "new" {
		t.Errorf("loaded %v", got)
	}
	info, err := os.Stat(filepath.Join(path, "runs", "a.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v: other users can read the runs", info.Mode(), err)
	}
	for i := 0; i < 2; i++ {
		if err := d.Delete("runs", "a"); err != nil {
			t.Error(err)
		}
	}
	if got := load(); len(got) != 0 {
		t.Errorf("loaded %v after the delete", got)
	}
}

func TestBadIDs(t *testing.T) {
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "..", "../x", `a\b`, ".hidden"} {
		if d.Save("runs", id, 1) == nil || d.Delete("runs", id) == nil {
			t.Errorf("id %q accepted", id)
		}
	}
}

func TestDamagedFileNamesTheFile(t *testing.T) {
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Save("runs", "a", 1); err != nil {
		t.Fatal(err)
	}
	err = d.Load("runs", func([]byte) error { return os.ErrInvalid })
	if err == nil || !strings.Contains(err.Error(), "a.json") {
		t.Errorf("error = %v", err)
	}
}
