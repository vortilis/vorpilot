// files_test.go — Unit tests for file transfer helpers (decodeChunkData,
// finishDownload, keepDownload, discardDownload).

package backend

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFinishDownload_MovesTheFileToItsName(t *testing.T) {
	dir := t.TempDir()
	tmpPath, finalPath := filepath.Join(dir, "a.txt.tmp"), filepath.Join(dir, "a.txt")
	f, err := os.Create(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("payload"); err != nil {
		t.Fatal(err)
	}
	if err := finishDownload(context.Background(), f, tmpPath, finalPath); err != nil {
		t.Fatalf("finishDownload: %v", err)
	}
	if got, err := os.ReadFile(finalPath); err != nil || string(got) != "payload" {
		t.Fatalf("final file = %q, %v; want the payload", got, err)
	}
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("temporary file still there: %v", err)
	}
}

// A close that fails means the data may not be on disk: the download must
// fail and leave neither file, never be reported complete.
func TestFinishDownload_FailedCloseFailsTheDownload(t *testing.T) {
	dir := t.TempDir()
	tmpPath, finalPath := filepath.Join(dir, "a.txt.tmp"), filepath.Join(dir, "a.txt")
	f, err := os.Create(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close() // a second Close fails like a failed flush would
	if err := finishDownload(context.Background(), f, tmpPath, finalPath); err == nil {
		t.Fatal("finishDownload succeeded after a failed close")
	}
	for _, p := range []string{tmpPath, finalPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s left behind: %v", filepath.Base(p), err)
		}
	}
}

// A download cancelled while its last message was already buffered: the
// frontend reported "not saved", so neither file may stay.
func TestFinishDownload_CancelledDownloadIsNotKept(t *testing.T) {
	dir := t.TempDir()
	tmpPath, finalPath := filepath.Join(dir, "a.txt.tmp"), filepath.Join(dir, "a.txt")
	f, err := os.Create(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := finishDownload(ctx, f, tmpPath, finalPath); !errors.Is(err, errDownloadCancelled) {
		t.Fatalf("finishDownload = %v, want errDownloadCancelled", err)
	}
	for _, p := range []string{tmpPath, finalPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s left behind: %v", filepath.Base(p), err)
		}
	}
}

// The same for a local-path download, whose file Scout wrote and closed.
func TestKeepDownload_CancelledLocalDownloadIsNotKept(t *testing.T) {
	dir := t.TempDir()
	tmpPath, finalPath := filepath.Join(dir, "b.bin.tmp"), filepath.Join(dir, "b.bin")
	if err := os.WriteFile(tmpPath, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := keepDownload(ctx, tmpPath, finalPath); !errors.Is(err, errDownloadCancelled) {
		t.Fatalf("keepDownload = %v, want errDownloadCancelled", err)
	}
	for _, p := range []string{tmpPath, finalPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s left behind: %v", filepath.Base(p), err)
		}
	}
	// Not cancelled: the file moves to its name.
	if err := os.WriteFile(tmpPath, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := keepDownload(context.Background(), tmpPath, finalPath); err != nil {
		t.Fatalf("keepDownload: %v", err)
	}
	if got, err := os.ReadFile(finalPath); err != nil || string(got) != "payload" {
		t.Fatalf("final file = %q, %v; want the payload", got, err)
	}
}

func TestDiscardDownload_RemovesTheTemporaryFile(t *testing.T) {
	tmpPath := filepath.Join(t.TempDir(), "a.txt.tmp")
	f, err := os.Create(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	discardDownload(f, tmpPath)
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("temporary file still there: %v", err)
	}
}

func TestDecodeChunkData_Base64(t *testing.T) {
	original := []byte{0x00, 0x01, 0x02, 0xFF, 0xFE, 0xFD}
	encoded := base64.StdEncoding.EncodeToString(original)

	chunk := FileChunk{
		DataBase64: encoded,
	}

	got, err := decodeChunkData(chunk)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != len(original) {
		t.Fatalf("length mismatch: got %d, want %d", len(got), len(original))
	}
	for i := range original {
		if got[i] != original[i] {
			t.Errorf("byte[%d] mismatch: got %d, want %d", i, got[i], original[i])
		}
	}
}

func TestDecodeChunkData_LegacyInts(t *testing.T) {
	original := []byte{0x00, 0x01, 0x02, 0xFF, 0xFE, 0xFD}
	ints := make([]int, len(original))
	for i, b := range original {
		ints[i] = int(b)
	}

	chunk := FileChunk{
		Data: ints,
	}

	got, err := decodeChunkData(chunk)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != len(original) {
		t.Fatalf("length mismatch: got %d, want %d", len(got), len(original))
	}
	for i := range original {
		if got[i] != original[i] {
			t.Errorf("byte[%d] mismatch: got %d, want %d", i, got[i], original[i])
		}
	}
}

func TestDecodeChunkData_InvalidBase64(t *testing.T) {
	chunk := FileChunk{
		DataBase64: "not-valid-base64!!!",
	}

	_, err := decodeChunkData(chunk)
	if err == nil {
		t.Fatal("expected error for invalid base64, got nil")
	}
}

func TestDecodeChunkData_Base64PriorityOverInts(t *testing.T) {
	// When both fields are set, DataBase64 takes priority
	b64Data := []byte{0xAA, 0xBB}
	intData := []byte{0xCC, 0xDD}

	chunk := FileChunk{
		DataBase64: base64.StdEncoding.EncodeToString(b64Data),
		Data:       []int{int(intData[0]), int(intData[1])},
	}

	got, err := decodeChunkData(chunk)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got[0] != 0xAA || got[1] != 0xBB {
		t.Errorf("expected base64 data [0xAA, 0xBB], got [0x%X, 0x%X]", got[0], got[1])
	}
}

func TestDecodeChunkData_EmptyChunk(t *testing.T) {
	chunk := FileChunk{}

	got, err := decodeChunkData(chunk)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected empty result, got %d bytes", len(got))
	}
}
