package reconciler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	_ CheckpointStore = (*MemoryCheckpointStore)(nil)
	_ CheckpointStore = (*FileCheckpointStore)(nil)
)

// MemoryCheckpointStore keeps an outbox cursor in process memory with mutex protection.
type MemoryCheckpointStore struct {
	mu  sync.Mutex
	cur string
}

// NewMemoryCheckpointStore constructs a MemoryCheckpointStore seeded with initial.
func NewMemoryCheckpointStore(initial string) *MemoryCheckpointStore {
	return &MemoryCheckpointStore{cur: strings.TrimSpace(initial)}
}

// Load returns the current in-memory outbox cursor.
func (m *MemoryCheckpointStore) Load(ctx context.Context) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if m == nil {
		return "", errors.New("nil memory checkpoint store")
	}
	m.mu.Lock()
	cur := m.cur
	m.mu.Unlock()
	return cur, nil
}

// Save stores cursor in process memory.
func (m *MemoryCheckpointStore) Save(ctx context.Context, cursor string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if m == nil {
		return errors.New("nil memory checkpoint store")
	}
	m.mu.Lock()
	m.cur = strings.TrimSpace(cursor)
	m.mu.Unlock()
	return nil
}

// FileCheckpointStore persists an outbox cursor atomically on local disk via fsync and rename.
type FileCheckpointStore struct {
	Path string
	mu   sync.Mutex
}

// NewFileCheckpointStore constructs a FileCheckpointStore writing to path.
func NewFileCheckpointStore(path string) *FileCheckpointStore {
	return &FileCheckpointStore{Path: path}
}

// Load reads the persisted cursor, returning ("", nil) when the file does not exist yet.
func (f *FileCheckpointStore) Load(ctx context.Context) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if f == nil {
		return "", errors.New("nil file checkpoint store")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	path := strings.TrimSpace(f.Path)
	if path == "" {
		return "", errors.New("checkpoint file path is empty")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("read checkpoint file: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}

// Save writes cursor to `<path>.tmp` (`0o600`), fsyncs it, and atomically renames it over path.
func (f *FileCheckpointStore) Save(ctx context.Context, cursor string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if f == nil {
		return errors.New("nil file checkpoint store")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	path := strings.TrimSpace(f.Path)
	if path == "" {
		return errors.New("checkpoint file path is empty")
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create checkpoint directory: %w", err)
		}
	}

	tmpPath := path + ".tmp"
	tmpFile, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open temp checkpoint file: %w", err)
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("chmod temp checkpoint file: %w", err)
	}
	payload := strings.TrimSpace(cursor)
	if payload != "" {
		payload += "\n"
	}
	if _, err := tmpFile.WriteString(payload); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp checkpoint file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("fsync temp checkpoint file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp checkpoint file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename checkpoint file: %w", err)
	}
	cleanupTmp = false
	return nil
}
