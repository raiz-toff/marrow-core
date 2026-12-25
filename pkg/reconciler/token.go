package reconciler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	maxTokenFileBytes         = 64 * 1024
	defaultTokenRecheckWindow = 5 * time.Second
)

var (
	_ TokenSource = (*StaticTokenSource)(nil)
	_ TokenSource = (*FileTokenSource)(nil)
)

// StaticTokenSource returns an in-memory PASETO bearer token for tests and short-lived jobs.
type StaticTokenSource struct {
	mu  sync.Mutex
	Val string
}

// NewStaticTokenSource constructs a StaticTokenSource initialized with token.
func NewStaticTokenSource(token string) *StaticTokenSource {
	return &StaticTokenSource{Val: token}
}

// SetToken replaces the stored bearer token safely across concurrent callers.
func (s *StaticTokenSource) SetToken(token string) {
	s.mu.Lock()
	s.Val = token
	s.mu.Unlock()
}

// Token returns the trimmed static bearer token or an error when empty.
func (s *StaticTokenSource) Token(ctx context.Context) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if s == nil {
		return "", errors.New("nil static token source")
	}
	s.mu.Lock()
	tok := strings.TrimSpace(s.Val)
	s.mu.Unlock()
	if tok == "" {
		return "", errors.New("static bearer token is empty")
	}
	if strings.ContainsAny(tok, " \t\r\n") {
		return "", errors.New("static bearer token contains whitespace")
	}
	return tok, nil
}

// FileTokenSource reads and caches a rotated workload PASETO token file (`<= 64 KiB`).
type FileTokenSource struct {
	Path string

	mu        sync.Mutex
	token     string
	modTime   time.Time
	size      int64
	fileInfo  os.FileInfo
	checkedAt time.Time
	now       func() time.Time
}

// NewFileTokenSource constructs a FileTokenSource backed by path.
func NewFileTokenSource(path string) *FileTokenSource {
	return &FileTokenSource{Path: path}
}

func (f *FileTokenSource) invalidate() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.checkedAt = time.Time{}
	f.mu.Unlock()
}

func (f *FileTokenSource) currentTime() time.Time {
	if f.now != nil {
		return f.now()
	}
	return time.Now()
}

// Token returns the cached PASETO token, re-reading disk on file changes or every 5s window.
func (f *FileTokenSource) Token(ctx context.Context) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if f == nil {
		return "", errors.New("nil file token source")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	path := strings.TrimSpace(f.Path)
	if path == "" {
		return "", errors.New("token file path is empty")
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("stat token file: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("token file %q is a directory", path)
	}
	if info.Size() > maxTokenFileBytes {
		return "", fmt.Errorf("token file exceeds %d bytes", maxTokenFileBytes)
	}

	now := f.currentTime()
	if f.token != "" &&
		!f.checkedAt.IsZero() &&
		now.Sub(f.checkedAt) < defaultTokenRecheckWindow &&
		f.size == info.Size() &&
		f.modTime.Equal(info.ModTime()) &&
		f.fileInfo != nil &&
		os.SameFile(f.fileInfo, info) {
		return f.token, nil
	}

	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open token file: %w", err)
	}
	defer file.Close()

	fdInfo, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("stat open token file: %w", err)
	}
	if fdInfo.IsDir() {
		return "", fmt.Errorf("token file %q is a directory", path)
	}
	if fdInfo.Size() > maxTokenFileBytes {
		return "", fmt.Errorf("token file exceeds %d bytes", maxTokenFileBytes)
	}

	raw, err := io.ReadAll(io.LimitReader(file, maxTokenFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("read token file: %w", err)
	}
	if len(raw) > maxTokenFileBytes {
		return "", fmt.Errorf("token file exceeds %d bytes", maxTokenFileBytes)
	}

	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", errors.New("token file is empty")
	}
	if strings.ContainsAny(tok, " \t\r\n") {
		return "", errors.New("token file contains internal whitespace")
	}

	f.token = tok
	f.modTime = fdInfo.ModTime()
	f.size = fdInfo.Size()
	f.fileInfo = fdInfo
	f.checkedAt = now
	return tok, nil
}
