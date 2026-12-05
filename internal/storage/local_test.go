package storage_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/munchdash/go-backend/internal/storage"
)

// Minimal valid 1x1 PNG file bytes.
var validPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

func TestLocalStoreSaveServeAndDelete(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewLocalStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	relPath, err := store.SaveImage(context.Background(), "products", bytes.NewReader(validPNG), 1024)
	if err != nil {
		t.Fatalf("SaveImage failed: %v", err)
	}
	if !strings.HasPrefix(relPath, "storage/products/") || !strings.HasSuffix(relPath, ".png") {
		t.Fatalf("unexpected relative path: %q", relPath)
	}

	// Verify file exists on disk.
	diskPath := filepath.Join(dir, strings.TrimPrefix(relPath, "storage/"))
	gotBytes, err := os.ReadFile(diskPath)
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if !bytes.Equal(gotBytes, validPNG) {
		t.Fatal("saved file content mismatch")
	}

	// Verify HTTP serving works and blocks directory listing.
	handler := store.HTTPHandler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/"+relPath, nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /%s status = %d, want 200", relPath, rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
	if !bytes.Equal(rec.Body.Bytes(), validPNG) {
		t.Fatal("served file body mismatch")
	}

	dirRec := httptest.NewRecorder()
	handler.ServeHTTP(dirRec, httptest.NewRequest(http.MethodGet, "/storage/products/", nil))
	if dirRec.Code != http.StatusNotFound {
		t.Fatalf("directory listing status = %d, want 404", dirRec.Code)
	}

	// Delete removes the file.
	if err := store.Delete(relPath); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := os.Stat(diskPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file to be deleted, stat err = %v", err)
	}
}

func TestLocalStoreValidation(t *testing.T) {
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("rejects oversized file", func(t *testing.T) {
		_, err := store.SaveImage(context.Background(), "products", bytes.NewReader(validPNG), 10)
		if !errors.Is(err, storage.ErrFileTooLarge) {
			t.Fatalf("err = %v, want ErrFileTooLarge", err)
		}
	})

	t.Run("rejects non-image payload", func(t *testing.T) {
		_, err := store.SaveImage(context.Background(), "products", strings.NewReader("<html>not an image</html>"), 1024)
		if !errors.Is(err, storage.ErrInvalidImageType) {
			t.Fatalf("err = %v, want ErrInvalidImageType", err)
		}
	})

	t.Run("rejects empty payload", func(t *testing.T) {
		_, err := store.SaveImage(context.Background(), "products", bytes.NewReader(nil), 1024)
		if !errors.Is(err, storage.ErrInvalidImageType) {
			t.Fatalf("err = %v, want ErrInvalidImageType", err)
		}
	})
}

func TestLocalStoreSaveDocument(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewLocalStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	validPDF := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")

	t.Run("saves PDF document", func(t *testing.T) {
		relPath, err := store.SaveDocument(context.Background(), "kitchens/kyb", bytes.NewReader(validPDF), 1024)
		if err != nil {
			t.Fatalf("SaveDocument PDF failed: %v", err)
		}
		if !strings.HasPrefix(relPath, "storage/kitchens/kyb/") || !strings.HasSuffix(relPath, ".pdf") {
			t.Fatalf("unexpected relative path: %q", relPath)
		}
	})

	t.Run("saves PNG document", func(t *testing.T) {
		relPath, err := store.SaveDocument(context.Background(), "kitchens/kyb", bytes.NewReader(validPNG), 1024)
		if err != nil {
			t.Fatalf("SaveDocument PNG failed: %v", err)
		}
		if !strings.HasSuffix(relPath, ".png") {
			t.Fatalf("unexpected relative path: %q", relPath)
		}
	})

	t.Run("rejects unsupported document types", func(t *testing.T) {
		_, err := store.SaveDocument(context.Background(), "kitchens/kyb", strings.NewReader("plain text"), 1024)
		if !errors.Is(err, storage.ErrInvalidDocumentType) {
			t.Fatalf("err = %v, want ErrInvalidDocumentType", err)
		}
	})

	t.Run("rejects oversized document", func(t *testing.T) {
		_, err := store.SaveDocument(context.Background(), "kitchens/kyb", bytes.NewReader(validPDF), 10)
		if !errors.Is(err, storage.ErrFileTooLarge) {
			t.Fatalf("err = %v, want ErrFileTooLarge", err)
		}
	})
}
