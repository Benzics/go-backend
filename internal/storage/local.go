package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	PublicURLPrefix = "storage/"

	// DefaultMaxImageBytes is the per-file size limit for uploaded images (5 MiB).
	DefaultMaxImageBytes int64 = 5 << 20

	// DefaultMaxDocumentBytes is the per-file size limit for uploaded verification documents (10 MiB).
	DefaultMaxDocumentBytes int64 = 10 << 20
)

var (
	ErrFileTooLarge        = errors.New("file exceeds maximum allowed size")
	ErrInvalidImageType    = errors.New("file must be a valid JPEG, PNG, WebP, or GIF image")
	ErrInvalidDocumentType = errors.New("file must be a valid JPEG, PNG, or PDF document")
)

var allowedImageExtensions = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/webp": ".webp",
	"image/gif":  ".gif",
}

var allowedDocumentExtensions = map[string]string{
	"image/jpeg":      ".jpg",
	"image/png":       ".png",
	"application/pdf": ".pdf",
}

// LocalStore persists uploaded files under a root directory and serves them under /storage/.
type LocalStore struct {
	rootDir string
}

func NewLocalStore(rootDir string) (*LocalStore, error) {
	cleaned := strings.TrimSpace(rootDir)
	if cleaned == "" {
		return nil, errors.New("storage: root directory is required")
	}

	absRoot, err := filepath.Abs(cleaned)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve root directory: %w", err)
	}

	return &LocalStore{rootDir: absRoot}, nil
}

// SaveImage validates the uploaded image's size and content type, writes it to <root>/<subdir>,
// and returns its public relative path ("storage/<subdir>/<filename>").
func (s *LocalStore) SaveImage(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	cleanSubdir, err := sanitizeSubdir(subdir)
	if err != nil {
		return "", err
	}

	if maxBytes <= 0 {
		maxBytes = DefaultMaxImageBytes
	}

	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return "", fmt.Errorf("read uploaded image: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return "", ErrFileTooLarge
	}
	if len(data) == 0 {
		return "", ErrInvalidImageType
	}

	mimeType := detectImageContentType(data)
	ext, ok := allowedImageExtensions[mimeType]
	if !ok {
		return "", ErrInvalidImageType
	}

	name, err := randomHex(16)
	if err != nil {
		return "", fmt.Errorf("generate image filename: %w", err)
	}
	filename := name + ext

	targetDir := filepath.Join(s.rootDir, filepath.FromSlash(cleanSubdir))
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", fmt.Errorf("create storage directory: %w", err)
	}

	targetPath := filepath.Join(targetDir, filename)
	if err := os.WriteFile(targetPath, data, 0o644); err != nil {
		return "", fmt.Errorf("write uploaded image: %w", err)
	}

	return PublicURLPrefix + path.Join(cleanSubdir, filename), nil
}

// SaveDocument validates an uploaded verification document's size and content type (JPEG, PNG, or PDF),
// writes it to <root>/<subdir>, and returns its public relative path ("storage/<subdir>/<filename>").
func (s *LocalStore) SaveDocument(ctx context.Context, subdir string, r io.Reader, maxBytes int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	cleanSubdir, err := sanitizeSubdir(subdir)
	if err != nil {
		return "", err
	}

	if maxBytes <= 0 {
		maxBytes = DefaultMaxDocumentBytes
	}

	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return "", fmt.Errorf("read uploaded document: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return "", ErrFileTooLarge
	}
	if len(data) == 0 {
		return "", ErrInvalidDocumentType
	}

	mimeType := detectDocumentContentType(data)
	ext, ok := allowedDocumentExtensions[mimeType]
	if !ok {
		return "", ErrInvalidDocumentType
	}

	name, err := randomHex(16)
	if err != nil {
		return "", fmt.Errorf("generate document filename: %w", err)
	}
	filename := name + ext

	targetDir := filepath.Join(s.rootDir, filepath.FromSlash(cleanSubdir))
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", fmt.Errorf("create storage directory: %w", err)
	}

	targetPath := filepath.Join(targetDir, filename)
	if err := os.WriteFile(targetPath, data, 0o644); err != nil {
		return "", fmt.Errorf("write uploaded document: %w", err)
	}

	return PublicURLPrefix + path.Join(cleanSubdir, filename), nil
}

// Delete removes a file previously returned by SaveImage. Missing files are ignored.
func (s *LocalStore) Delete(publicPath string) error {
	trimmed := strings.TrimPrefix(strings.TrimSpace(publicPath), "/")
	if !strings.HasPrefix(trimmed, PublicURLPrefix) {
		return nil
	}

	rel := strings.TrimPrefix(trimmed, PublicURLPrefix)
	cleanRel := filepath.Clean(filepath.FromSlash(rel))
	if cleanRel == "." || strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(cleanRel) {
		return errors.New("storage: invalid path")
	}

	fullPath := filepath.Join(s.rootDir, cleanRel)
	if !isWithinRoot(s.rootDir, fullPath) {
		return errors.New("storage: path escapes root directory")
	}

	err := os.Remove(fullPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// HTTPHandler serves stored public files at /storage/* with directory listing disabled.
func (s *LocalStore) HTTPHandler() http.Handler {
	fileServer := http.StripPrefix("/storage/", http.FileServer(&noDirFileSystem{fs: http.Dir(s.rootDir)}))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		fileServer.ServeHTTP(w, r)
	})
}

func detectImageContentType(data []byte) string {
	// http.DetectContentType handles JPEG, PNG, GIF, and WebP (RIFF....WEBP).
	if len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	return http.DetectContentType(data)
}

func detectDocumentContentType(data []byte) string {
	if bytes.HasPrefix(data, []byte("%PDF-")) {
		return "application/pdf"
	}
	return http.DetectContentType(data)
}

func sanitizeSubdir(subdir string) (string, error) {
	cleaned := strings.Trim(path.Clean("/"+strings.TrimSpace(subdir)), "/")
	if cleaned == "" || cleaned == "." || strings.Contains(cleaned, "..") {
		return "", errors.New("storage: invalid subdirectory")
	}
	return cleaned, nil
}

func randomHex(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type noDirFileSystem struct {
	fs http.FileSystem
}

func (nfs *noDirFileSystem) Open(name string) (http.File, error) {
	f, err := nfs.fs.Open(name)
	if err != nil {
		return nil, err
	}

	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if stat.IsDir() {
		_ = f.Close()
		return nil, os.ErrNotExist
	}

	return f, nil
}
