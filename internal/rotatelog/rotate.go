// Package rotatelog writes size-rotated process logs for daemon mode.
package rotatelog

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Defaults match the SPEC: about 50 MiB and 10 retained files.
const (
	DefaultMaxBytes int64 = 50 << 20
	DefaultMaxFiles       = 10
)

// Writer appends to path and rotates when the file reaches MaxBytes.
// MaxFiles retained backups are kept as path.1 .. path.N (newest is .1).
type Writer struct {
	Path     string
	MaxBytes int64
	MaxFiles int

	mu   sync.Mutex
	file *os.File
	size int64
}

// Open creates or appends Path. MaxBytes and MaxFiles fall back to defaults
// when zero or negative.
func Open(path string, maxBytes int64, maxFiles int) (*Writer, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	w := &Writer{Path: path, MaxBytes: maxBytes, MaxFiles: maxFiles}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Writer) open() error {
	if err := os.MkdirAll(filepath.Dir(w.Path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(w.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	w.file = f
	w.size = info.Size()
	return nil
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return 0, fmt.Errorf("rotatelog: closed")
	}
	if w.size > 0 && w.size+int64(len(p)) > w.MaxBytes {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func (w *Writer) rotateLocked() error {
	if err := w.file.Close(); err != nil {
		return err
	}
	w.file = nil
	for i := w.MaxFiles - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", w.Path, i)
		dst := fmt.Sprintf("%s.%d", w.Path, i+1)
		if i+1 > w.MaxFiles {
			_ = os.Remove(src)
			continue
		}
		if _, err := os.Stat(src); err != nil {
			continue
		}
		_ = os.Remove(dst)
		if err := os.Rename(src, dst); err != nil {
			return err
		}
	}
	backup := w.Path + ".1"
	_ = os.Remove(backup)
	if err := os.Rename(w.Path, backup); err != nil && !os.IsNotExist(err) {
		return err
	}
	return w.open()
}

// Tee writes every byte to Primary and, when isError reports true for the
// written slice, also to Errors. isError is called with the same p passed to
// Write. Both sinks receive the full line when isError is true.
type Tee struct {
	Primary ioWriter
	Errors  ioWriter
	IsError func([]byte) bool
}

type ioWriter interface {
	Write([]byte) (int, error)
	Close() error
}

func (t *Tee) Write(p []byte) (int, error) {
	n, err := t.Primary.Write(p)
	if err != nil {
		return n, err
	}
	if t.Errors != nil && t.IsError != nil && t.IsError(p) {
		if _, err := t.Errors.Write(p); err != nil {
			return n, err
		}
	}
	return n, nil
}

func (t *Tee) Close() error {
	var first error
	if t.Primary != nil {
		first = t.Primary.Close()
	}
	if t.Errors != nil {
		if err := t.Errors.Close(); first == nil {
			first = err
		}
	}
	return first
}
