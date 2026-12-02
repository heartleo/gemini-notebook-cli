package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigRoundTripAndReplacement(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	initial, err := Load(path)
	if err != nil || initial.Project != "" {
		t.Fatalf("missing config: %+v %v", initial, err)
	}
	if err := Save(path, Config{Project: "first", Notebook: "notebooks/n"}); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Config{Project: "second"}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || got.Project != "second" || got.Notebook != "" {
		t.Fatalf("config=%+v err=%v", got, err)
	}
	files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".config-*"))
	if err != nil || len(files) != 0 {
		t.Fatal("temporary config files left behind")
	}
	if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("invalid configuration was ignored")
	}
}
