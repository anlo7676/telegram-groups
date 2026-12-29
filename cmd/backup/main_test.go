package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestBoundary(t *testing.T) {
	dir := t.TempDir()
	if _, err := backup(context.Background(), dir, "mysql", filepath.Join(dir, "config"), ""); err == nil {
		t.Fatal("wrong schema")
	}
}
func TestSnapshot(t *testing.T) {
	source := os.Getenv("TEST_BACKUP_CNF")
	if source == "" {
		t.Skip("requires isolated mysql clients")
	}
	path, err := backup(context.Background(), t.TempDir(), "tg_groups_test", source, source)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() < 100 {
		t.Fatal("missing snapshot")
	}
}
