package files

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Document struct {
	Path    string
	Content string
}

// Expand turns paths (files, globs, or directories) into a sorted, de-duplicated
// list of regular file paths. Directories are walked recursively. A literal path
// that does not exist returns an error.
func Expand(paths []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, p := range paths {
		matches, err := filepath.Glob(p)
		if err != nil {
			return nil, fmt.Errorf("bad glob %q: %w", p, err)
		}
		if matches == nil {
			if hasGlobMeta(p) {
				return nil, fmt.Errorf("glob %q matched no files", p)
			}
			matches = []string{p} // literal path: let os.Stat produce the error
		}
		for _, m := range matches {
			info, err := os.Stat(m)
			if err != nil {
				return nil, fmt.Errorf("cannot access %q: %w", m, err)
			}
			if info.IsDir() {
				err := filepath.WalkDir(m, func(path string, d fs.DirEntry, err error) error {
					if err != nil {
						return err
					}
					if !d.IsDir() {
						add(path)
					}
					return nil
				})
				if err != nil {
					return nil, err
				}
			} else {
				add(m)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// hasGlobMeta reports whether p contains any filepath glob metacharacters.
func hasGlobMeta(p string) bool {
	return strings.ContainsAny(p, "*?[")
}

// EstimateTokens approximates token count as len(s)/4 (rounded up).
func EstimateTokens(s string) int {
	return (len(s) + 3) / 4
}

// Chunk packs documents into chunks whose estimated token count stays under
// maxTokens. Each document is prefixed with a "// file: <path>" header.
// A single document larger than the budget is split across multiple chunks.
func Chunk(docs []Document, maxTokens int) []string {
	if maxTokens <= 0 {
		panic(fmt.Sprintf("Chunk: maxTokens must be positive, got %d", maxTokens))
	}
	maxChars := maxTokens * 4
	var chunks []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			chunks = append(chunks, b.String())
			b.Reset()
		}
	}
	for _, d := range docs {
		header := "// file: " + d.Path + "\n"
		size := len(header) + len(d.Content) + 1
		if b.Len()+size > maxChars {
			flush()
		}
		if size <= maxChars {
			b.Grow(size)
			b.WriteString(header)
			b.WriteString(d.Content)
			b.WriteByte('\n')
			continue
		}

		// Keep byte boundaries, even within UTF-8. Only the first and last
		// content chunks need to join text from different strings.
		for len(header) > maxChars {
			chunks = append(chunks, header[:maxChars])
			header = header[maxChars:]
		}
		n := maxChars - len(header)
		if n > len(d.Content) {
			chunks = append(chunks, header+d.Content+"\n")
			continue
		}
		chunks = append(chunks, header+d.Content[:n])
		content := d.Content[n:]
		for len(content) >= maxChars {
			chunks = append(chunks, content[:maxChars])
			content = content[maxChars:]
		}
		chunks = append(chunks, content+"\n")
	}
	flush()
	return chunks
}
