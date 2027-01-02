// Package confine keeps HTTP filesystem paths inside an operator root.
package confine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
)

const RootEnv = "AGENT_FACTORY_ALLOWED_ROOT"

// RootFromEnv returns the operator-configured HTTP filesystem root.
func RootFromEnv() string {
	return strings.TrimSpace(os.Getenv(RootEnv))
}

// Path resolves candidate inside root. An empty root refuses host paths.
func Path(root, candidate string) (string, error) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", errs.Refuse("path is required")
	}
	root = strings.TrimSpace(root)
	if root == "" {
		return "", errs.Refuse("HTTP path loads require AGENT_FACTORY_ALLOWED_ROOT; send an inline payload")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", errs.Refuse("allowed root is invalid")
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", errs.Refuse("allowed root is invalid")
	}
	absRoot = resolvedRoot
	joined := candidate
	if !filepath.IsAbs(candidate) {
		joined = filepath.Join(absRoot, candidate)
	}
	absPath, err := filepath.Abs(joined)
	if err != nil {
		return "", errs.Refuse("path is invalid")
	}
	resolvedPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", &errs.Forbidden{Reason: "path escapes the allowed root"}
	}
	absPath = resolvedPath
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", &errs.Forbidden{Reason: "path escapes the allowed root"}
	}
	if strings.Contains(candidate, "..") {
		clean := filepath.Clean(candidate)
		if strings.Contains(clean, "..") {
			return "", &errs.Forbidden{Reason: "path escapes the allowed root"}
		}
	}
	return absPath, nil
}

// PathForWrite confines candidate inside root even when the leaf does not exist yet.
func PathForWrite(root, candidate string) (string, error) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", errs.Refuse("path is required")
	}
	if strings.ContainsRune(candidate, 0) {
		return "", &errs.Forbidden{Reason: "path escapes the allowed root"}
	}
	root = strings.TrimSpace(root)
	if root == "" {
		return "", errs.Refuse("HTTP path loads require AGENT_FACTORY_ALLOWED_ROOT; send an inline payload")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", errs.Refuse("allowed root is invalid")
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", errs.Refuse("allowed root is invalid")
	}
	joined := candidate
	if !filepath.IsAbs(candidate) {
		joined = filepath.Join(resolvedRoot, candidate)
	}
	absPath, err := filepath.Abs(joined)
	if err != nil {
		return "", errs.Refuse("path is invalid")
	}
	if _, err := os.Lstat(absPath); err == nil {
		return Path(resolvedRoot, candidate)
	}
	ancestor := absPath
	var missing []string
	for {
		if _, err := os.Lstat(ancestor); err == nil {
			break
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return "", &errs.Forbidden{Reason: "path escapes the allowed root"}
		}
		missing = append([]string{filepath.Base(ancestor)}, missing...)
		ancestor = parent
	}
	confinedAncestor, err := Path(resolvedRoot, ancestor)
	if err != nil {
		return "", err
	}
	out := confinedAncestor
	for _, part := range missing {
		if part == ".." || part == "." || part == "" {
			return "", &errs.Forbidden{Reason: "path escapes the allowed root"}
		}
		out = filepath.Join(out, part)
	}
	rel, err := filepath.Rel(resolvedRoot, out)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", &errs.Forbidden{Reason: "path escapes the allowed root"}
	}
	return out, nil
}

// SafeSegment rejects traversal and host separators in a single path token.
func SafeSegment(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errs.Refuse("path segment is required")
	}
	if strings.ContainsRune(value, 0) || strings.ContainsAny(value, `/\`) || strings.Contains(value, "..") {
		return errs.Refuse("path segment is invalid")
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		return errs.Refuse("path segment is invalid")
	}
	return nil
}

// MustExist is Path plus a directory or file existence check.
func MustExist(root, candidate string) (string, error) {
	path, err := Path(root, candidate)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("path is not readable")
	}
	return path, nil
}
