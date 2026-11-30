// reveal.go - Cross-platform file operations for Wails
//
// Provides functions to:
// - Get Downloads path
// - Save generated text (table exports) to the Downloads folder
// - Reveal files in OS file manager
//
// Platform-specific implementations in reveal_darwin.go, reveal_windows.go, reveal_linux.go

package backend

import (
	"fmt"
	"os"
	"path/filepath"
)

// GetDownloadsPath returns the user's Downloads folder path
func (b *ScoutBackend) GetDownloadsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Downloads")
}

// SaveTextFileRequest is the request for saving generated text (a CSV or JSON
// export of a table) to Downloads. The text travels as one JSON string: a byte
// array would cross the Wails bridge as a JSON array of numbers, about four
// times the file's size.
type SaveTextFileRequest struct {
	FileName string `json:"fileName"`
	Text     string `json:"text"` // written as UTF-8, byte for byte
}

// SaveFileResponse is the response from SaveTextFile
type SaveFileResponse struct {
	Path  string `json:"path"`  // Full path to saved file
	Error string `json:"error"` // Empty on success
}

// SaveTextFile saves text to the Downloads folder and returns the full path of
// the saved file. The name is reduced to its base (no directory can be named
// from the page); an existing file gets a suffix like (1), (2).
func (b *ScoutBackend) SaveTextFile(req SaveTextFileRequest) SaveFileResponse {
	downloadsPath := b.GetDownloadsPath()
	if downloadsPath == "" {
		return SaveFileResponse{Error: "could not determine Downloads folder"}
	}
	name := filepath.Base(req.FileName)
	if name == "." || name == string(filepath.Separator) || name == "" {
		return SaveFileResponse{Error: "a file name is required"}
	}

	targetPath := uniqueFilePath(filepath.Join(downloadsPath, name))
	if err := os.WriteFile(targetPath, []byte(req.Text), 0644); err != nil {
		return SaveFileResponse{Error: fmt.Sprintf("failed to save file: %v", err)}
	}
	return SaveFileResponse{Path: targetPath}
}

// uniqueFilePath returns a unique path by adding (1), (2) etc. if file exists
func uniqueFilePath(path string) string {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return path
	}

	dir := filepath.Dir(path)
	ext := filepath.Ext(path)
	name := path[:len(path)-len(ext)]
	name = filepath.Base(name)

	for i := 1; i < 1000; i++ {
		newPath := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", name, i, ext))
		if _, err := os.Stat(newPath); os.IsNotExist(err) {
			return newPath
		}
	}

	// Fallback - should never happen
	return path
}

// RevealInFinder opens the file manager with the file selected.
// Platform-specific implementation in reveal_*.go files.
func (b *ScoutBackend) RevealInFinder(path string) error {
	return revealInFinder(path)
}
