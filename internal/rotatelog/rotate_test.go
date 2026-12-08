package rotatelog_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/rotatelog"
)

func TestRotateKeepsNBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sdf.log")
	w, err := rotatelog.Open(path, 32, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for i := 0; i < 10; i++ {
		if _, err := w.Write([]byte(strings.Repeat("x", 20) + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".3"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".4"); !os.IsNotExist(err) {
		t.Fatalf("expected no .4, got %v", err)
	}
}

func TestTeeCopiesErrors(t *testing.T) {
	dir := t.TempDir()
	full, err := rotatelog.Open(filepath.Join(dir, "full.log"), 1<<20, 2)
	if err != nil {
		t.Fatal(err)
	}
	errs, err := rotatelog.Open(filepath.Join(dir, "err.log"), 1<<20, 2)
	if err != nil {
		t.Fatal(err)
	}
	tee := &rotatelog.Tee{
		Primary: full,
		Errors:  errs,
		IsError: func(p []byte) bool { return strings.Contains(string(p), "error:") },
	}
	defer tee.Close()
	if _, err := tee.Write([]byte("info ok\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := tee.Write([]byte("error: boom\n")); err != nil {
		t.Fatal(err)
	}
	fullBody, _ := os.ReadFile(filepath.Join(dir, "full.log"))
	errBody, _ := os.ReadFile(filepath.Join(dir, "err.log"))
	if !strings.Contains(string(fullBody), "info ok") || !strings.Contains(string(fullBody), "error: boom") {
		t.Fatalf("full=%q", fullBody)
	}
	if strings.Contains(string(errBody), "info ok") || !strings.Contains(string(errBody), "error: boom") {
		t.Fatalf("err=%q", errBody)
	}
}
