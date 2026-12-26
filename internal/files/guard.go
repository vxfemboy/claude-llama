package files

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Guard confines file access to a workspace root and blocks sensitive paths.
type Guard struct {
	root string
	deny []string
}

var defaultDeny = []string{".git", ".env", "secrets"}

// NewGuard creates a Guard rooted at root (resolved to an absolute, symlink-free path).
func NewGuard(root string) (*Guard, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("workspace root %q: %w", root, err)
	}
	return &Guard{root: resolved, deny: defaultDeny}, nil
}

// check rejects paths that resolve outside the root or match a denied segment.
func (g *Guard) check(p string) error {
	abs, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return fmt.Errorf("cannot access %q: %w", p, err)
	}
	rel, err := filepath.Rel(g.root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("path %q is outside workspace root %q", p, g.root)
	}
	for _, seg := range strings.Split(rel, string(os.PathSeparator)) {
		for _, d := range g.deny {
			if seg == d {
				return fmt.Errorf("path %q is blocked (matches %q)", p, d)
			}
		}
	}
	return nil
}

// ReadAll expands the paths, rejects any that escape the root or match the deny-list,
// skips binary files (with a stderr warning), and reads the rest into Documents.
func (g *Guard) ReadAll(paths []string) ([]Document, error) {
	fileList, err := Expand(paths)
	if err != nil {
		return nil, err
	}
	var docs []Document
	for _, f := range fileList {
		if err := g.check(f); err != nil {
			return nil, err
		}
		file, err := os.Open(f)
		if err != nil {
			return nil, fmt.Errorf("read %q: %w", f, err)
		}
		content, binary, err := readText(file)
		_ = file.Close()
		if err != nil {
			return nil, fmt.Errorf("read %q: %w", f, err)
		}
		if binary {
			fmt.Fprintf(os.Stderr, "claude-llama: skipping binary file %q\n", f)
			continue
		}
		docs = append(docs, Document{Path: f, Content: content})
	}
	return docs, nil
}

const binaryWindow = 512

// readText reads only the classification window until the file passes the binary check.
func readText(f fs.File) (content string, binary bool, err error) {
	prefix, err := io.ReadAll(io.LimitReader(f, binaryWindow))
	if err != nil {
		return "", false, err
	}
	if isBinary(prefix) {
		return "", true, nil
	}
	if len(prefix) < binaryWindow {
		return string(prefix), false, nil
	}

	var text strings.Builder
	scratch := prefix
	if info, err := f.Stat(); err == nil {
		if size := info.Size(); size >= binaryWindow && size <= math.MaxInt {
			text.Grow(int(size))
			if remaining := int(size) - len(prefix); remaining > len(scratch) {
				scratch = make([]byte, min(remaining, 32<<10))
			}
		}
	}
	text.Write(prefix)
	// Hide File.WriteTo so CopyBuffer uses our scratch space even for small files.
	if _, err := io.CopyBuffer(&text, struct{ io.Reader }{f}, scratch); err != nil {
		return "", false, err
	}
	if text.Cap()/2 > text.Len() {
		// Avoid retaining a large allocation if the file shrank after Stat.
		return strings.Clone(text.String()), false, nil
	}
	return text.String(), false, nil
}

// isBinary reports whether b looks binary (contains a NUL byte in the first 512 bytes).
func isBinary(b []byte) bool {
	return bytes.IndexByte(b[:min(len(b), binaryWindow)], 0) >= 0
}
