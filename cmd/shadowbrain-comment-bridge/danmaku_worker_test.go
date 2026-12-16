package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDanmakuWorkerValidatesPrivateKeyBeforeClaim(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key := writePrivateSecret(t, "private-placeholder")
	args := []string{"--queue-dir", dir, "--openai-api-key-file", key}
	if err := runDanmakuWorker(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	id := filepath.Join(dir, strings.Repeat("c", 64))
	if err := os.WriteFile(id+".request.json", []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{args, args[:2], {"--queue-dir", dir, "--openai-api-key-file", "relative"}, {"--queue-dir", dir, "--codex-bin", "/unused"}} {
		if err := runDanmakuWorker(t.Context(), bad); err == nil || strings.Contains(err.Error(), "private-placeholder") {
			t.Fatal("invalid credentials or arguments not rejected safely")
		}
	}
	if _, err := os.Stat(id + ".claim"); !os.IsNotExist(err) {
		t.Fatal("invalid key claimed a batch")
	}
}
