package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"bxw/internal/osport"
)

// ScreenshotsDir returns the dedicated directory where PNG screenshots are stored.
func ScreenshotsDir() string {
	return osport.Current().ScreenshotsDir()
}

func putToDir(dir string, data []byte, ext string) (uri string, hash string, target string, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", "", err
	}

	h := sha256.Sum256(data)
	hash = hex.EncodeToString(h[:])
	fileName := hash
	if ext != "" {
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		fileName += ext
	}

	target = filepath.Join(dir, fileName)
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return "", "", "", err
	}

	uri = fmt.Sprintf("bxw://cache/%s", fileName)
	return uri, hash, target, nil
}

// Put stores data in the content-addressed cache and returns its resource URI and SHA-256 hash.
func Put(data []byte, ext string) (uri string, hash string, err error) {
	uri, hash, _, err = putToDir(osport.Current().CacheDir(), data, ext)
	return uri, hash, err
}

// PutScreenshot stores a PNG screenshot in the dedicated screenshots folder and
// returns its resource URI and absolute file path.
func PutScreenshot(data []byte) (uri string, target string, err error) {
	uri, _, target, err = putToDir(ScreenshotsDir(), data, ".png")
	return uri, target, err
}

// Get retrieves data from the cache (or screenshots folder) by filename or URI.
func Get(ref string) ([]byte, error) {
	return os.ReadFile(FilePath(ref))
}

// FilePath returns the absolute disk path for a cached resource or screenshot.
func FilePath(ref string) string {
	p := osport.Current()
	ref = strings.TrimPrefix(ref, "bxw://cache/")
	cachePath := filepath.Join(p.CacheDir(), ref)
	if _, err := os.Stat(cachePath); err == nil {
		return cachePath
	}
	shotPath := filepath.Join(ScreenshotsDir(), ref)
	if _, err := os.Stat(shotPath); err == nil {
		return shotPath
	}
	return cachePath
}

// EvictLRU enforces the maxCacheMB limit by removing the oldest accessed files.
func EvictLRU(maxMB int) (evictedCount int, evictedBytes int64, err error) {
	if maxMB <= 0 {
		return 0, 0, nil
	}
	maxBytes := int64(maxMB) * 1024 * 1024

	p := osport.Current()
	cacheDir := p.CacheDir()

	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}

	type fileMeta struct {
		path    string
		size    int64
		modTime time.Time
	}

	var files []fileMeta
	var totalBytes int64

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, fileMeta{
			path:    filepath.Join(cacheDir, e.Name()),
			size:    info.Size(),
			modTime: info.ModTime(),
		})
		totalBytes += info.Size()
	}

	if totalBytes <= maxBytes {
		return 0, 0, nil
	}

	// Sort oldest first
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.Before(files[j].modTime)
	})

	for _, f := range files {
		if totalBytes <= maxBytes {
			break
		}
		if err := os.Remove(f.path); err == nil {
			totalBytes -= f.size
			evictedBytes += f.size
			evictedCount++
		}
	}

	return evictedCount, evictedBytes, nil
}

// Clean removes all cached items.
func Clean() (int, int64, error) {
	p := osport.Current()
	cacheDir := p.CacheDir()
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}

	count := 0
	var bytes int64
	for _, e := range entries {
		if !e.IsDir() {
			if info, err := e.Info(); err == nil {
				bytes += info.Size()
			}
			if err := os.Remove(filepath.Join(cacheDir, e.Name())); err == nil {
				count++
			}
		}
	}
	return count, bytes, nil
}
