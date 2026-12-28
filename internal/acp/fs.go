package acp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

// ValidateCwd canonicalizes cwd, verifies it is an existing directory, and checks allowedRoots when non-empty.
func ValidateCwd(rawCwd string, allowedRoots []string) (string, error) {
	trimmed := strings.TrimSpace(rawCwd)
	if trimmed == "" {
		return "", domain.WrapError(domain.ErrInvalidCwd, "cwd is required", nil)
	}
	expanded := expandTilde(trimmed)
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", domain.WrapError(domain.ErrInvalidCwd, fmt.Sprintf("resolve cwd %q", rawCwd), err)
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", domain.WrapError(domain.ErrInvalidCwd, fmt.Sprintf("cwd %q does not exist", rawCwd), err)
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return "", domain.WrapError(domain.ErrInvalidCwd, fmt.Sprintf("cwd %q is not a directory", rawCwd), err)
	}

	if len(allowedRoots) > 0 {
		allowed := false
		for _, root := range allowedRoots {
			if strings.TrimSpace(root) == "" {
				continue
			}
			root = expandTilde(root)
			rootAbs, err := filepath.Abs(root)
			if err != nil {
				continue
			}
			rootCanon, err := filepath.EvalSymlinks(rootAbs)
			if err != nil {
				continue
			}
			if isPathWithin(canonical, rootCanon) {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", domain.WrapError(domain.ErrInvalidCwd, fmt.Sprintf("cwd %q is outside allowed_roots", canonical), nil)
		}
	}
	return canonical, nil
}

// ResolveInCwd resolves target (relative or absolute) and verifies it stays within canonicalCwd, including symlinks.
func ResolveInCwd(canonicalCwd, target string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", domain.WrapError(domain.ErrPathOutsideCwd, "empty path", nil)
	}
	var candidate string
	if filepath.IsAbs(target) {
		candidate = filepath.Clean(target)
	} else {
		candidate = filepath.Join(canonicalCwd, target)
	}

	// Resolve symlinks on the target if it exists, or on the nearest existing ancestor for new files.
	resolved, err := evalSymlinksAllowMissing(candidate)
	if err != nil {
		return "", domain.WrapError(domain.ErrPathOutsideCwd, fmt.Sprintf("resolve path %q", target), err)
	}
	if !isPathWithin(resolved, canonicalCwd) {
		return "", domain.WrapError(domain.ErrPathOutsideCwd, fmt.Sprintf("path %q escapes cwd %q", target, canonicalCwd), nil)
	}
	return resolved, nil
}

func expandTilde(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func evalSymlinksAllowMissing(path string) (string, error) {
	return evalSymlinksAllowMissingDepth(path, 0)
}

func evalSymlinksAllowMissingDepth(path string, depth int) (string, error) {
	if depth > 40 {
		return "", fmt.Errorf("too many symlink hops resolving %q", path)
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved, nil
	}
	// Walk up until we find an existing path component. If a component is a dangling symlink,
	// follow its target and resolve recursively so dangling symlinks cannot escape cwd.
	var missing []string
	cur := filepath.Clean(path)
	for {
		if info, err := os.Lstat(cur); err == nil && info.Mode()&os.ModeSymlink != 0 {
			linkTarget, rErr := os.Readlink(cur)
			if rErr != nil {
				return "", rErr
			}
			if !filepath.IsAbs(linkTarget) {
				linkTarget = filepath.Join(filepath.Dir(cur), linkTarget)
			}
			next := linkTarget
			if len(missing) > 0 {
				next = filepath.Join(append([]string{linkTarget}, missing...)...)
			}
			return evalSymlinksAllowMissingDepth(next, depth+1)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(path), nil
		}
		missing = append([]string{filepath.Base(cur)}, missing...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, missing...)
			return filepath.Join(parts...), nil
		}
	}
}

func isPathWithin(target, root string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func readTextFileLines(path string, line *int64, limit *int64) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	content := string(data)
	if line == nil && limit == nil {
		return content, nil
	}
	lines := strings.Split(content, "\n")
	start := 0
	if line != nil && *line > 1 {
		start = int(*line - 1)
	}
	if start >= len(lines) {
		return "", nil
	}
	end := len(lines)
	if limit != nil && *limit >= 0 && start+int(*limit) < end {
		end = start + int(*limit)
	}
	return strings.Join(lines[start:end], "\n"), nil
}
