package safety

import (
	"os"
	"path/filepath"
	"strings"

	"bxw/internal/exit"
)

var blockedPathSegments = []string{
	"/.ssh/",
	"/.aws/",
	"/.gnupg/",
	"/.kube/",
	"/.docker/",
	"/.git/",
	"/appdata/local/bxw/",
	"/appdata/local/google/chrome/user data/",
	"/appdata/local/microsoft/edge/user data/",
	"/windows/system32/",
	"/etc/",
	"/root/",
}

var blockedExtensions = []string{
	".env",
	".pem",
	".key",
	".pfx",
	".p12",
}

var blockedFilenames = []string{
	"id_rsa",
	"id_ed25519",
	"credentials",
	"secrets",
	"mcp_config.json",
	"claude_desktop_config.json",
	"permissions.json",
}

// ValidateUploadPath resolves symlinks and rejects directories, broken links,
// and sensitive local paths/files (SSH keys, cloud credentials, browser user
// data, .env/.pem/.key files, MCP configs).
func ValidateUploadPath(path string) error {
	if strings.TrimSpace(path) == "" {
		return exit.New(exit.Validation, "upload blocked: empty path")
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return exit.New(exit.Permission, "upload blocked: cannot resolve %q: %v", path, err)
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return exit.New(exit.Permission, "upload blocked: unreadable or broken path %q: %v", path, err)
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return exit.New(exit.Permission, "upload blocked: cannot stat %q: %v", path, err)
	}
	if !info.Mode().IsRegular() {
		return exit.New(exit.Permission, "upload blocked: %q is not a regular file", path)
	}

	if isSensitivePath(abs) || isSensitivePath(resolved) {
		return exit.New(exit.Permission, "upload blocked: sensitive local path %q", path)
	}
	return nil
}

func isSensitivePath(p string) bool {
	norm := strings.ToLower(filepath.ToSlash(p))
	for _, seg := range blockedPathSegments {
		if strings.Contains(norm, seg) || strings.HasPrefix(norm, seg) {
			return true
		}
	}

	base := strings.ToLower(filepath.Base(p))
	for _, name := range blockedFilenames {
		if base == name {
			return true
		}
	}
	for _, ext := range blockedExtensions {
		if base == ext || strings.HasSuffix(base, ext) || strings.HasPrefix(base, ext+".") {
			return true
		}
	}
	return false
}
