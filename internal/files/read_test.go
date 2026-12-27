package files

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExpandFileGlobAndDir(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "A")
	writeFile(t, filepath.Join(dir, "b.txt"), "B")
	writeFile(t, filepath.Join(dir, "sub", "c.txt"), "C")

	// directory expands recursively
	got, err := Expand([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("dir expand got %d files, want 3: %v", len(got), got)
	}

	// glob expands
	got, err = Expand([]string{filepath.Join(dir, "*.txt")})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("glob expand got %d files, want 2: %v", len(got), got)
	}
}

func TestExpandMissingPathErrors(t *testing.T) {
	_, err := Expand([]string{filepath.Join(t.TempDir(), "nope.txt")})
	if err == nil {
		t.Fatal("expected error for missing path, got nil")
	}
}

func TestExpandDeduplicates(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "A")
	p := filepath.Join(dir, "a.txt")
	got, err := Expand([]string{p, p})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("Expand with duplicate path got %d files, want 1: %v", len(got), got)
	}
}

func TestExpandGlobNoMatchErrors(t *testing.T) {
	dir := t.TempDir()
	_, err := Expand([]string{filepath.Join(dir, "*.go")})
	if err == nil {
		t.Fatal("expected error for glob matching no files, got nil")
	}
}

func TestExpandBatchedGlobs(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	for _, name := range []string{"a-1", "a-2", "ab", "猫-1", "sub/entry"} {
		writeFile(t, path(name), "data")
	}
	patterns := []string{path("猫-?"), path("a-[12]"), path("a-1*"), path("su*")}
	want := []string{path("a-1"), path("a-2"), path("sub/entry"), path("猫-1")}
	got, err := Expand(patterns)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Expand = %v, %v, want %v", got, err, want)
	}

	writeFile(t, path("a-3"), "new")
	got, err = Expand([]string{path("a-?"), path("a-3*")})
	want = []string{path("a-1"), path("a-2"), path("a-3")}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("second Expand = %v, %v, want %v", got, err, want)
	}

	got, err = Expand([]string{path("a-*")})
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("single glob = %v, %v, want %v", got, err, want)
	}
}

func TestGlobDirectoryRefresh(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "current")
	pattern := filepath.Join(dir, "a*")
	var listing globDirectory
	check := func(name string, stamp int64) {
		t.Helper()
		when := time.Unix(stamp, 0)
		if err := os.Chtimes(dir, when, when); err != nil {
			t.Fatal(err)
		}
		got, err := listing.glob([]string{pattern, pattern})
		want := []string{filepath.Join(dir, name)}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("glob = %v, %v, want %v", got, err, want)
		}
	}

	writeFile(t, filepath.Join(dir, "a1"), "data")
	check("a1", 1000000000)
	if err := os.Rename(filepath.Join(dir, "a1"), filepath.Join(dir, "a2")); err != nil {
		t.Fatal(err)
	}
	check("a2", 1000000100)

	// Replace the directory but keep its timestamp.
	if err := os.Rename(dir, filepath.Join(base, "old")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "a3"), "data")
	check("a3", 1000000100)

	for _, other := range []string{filepath.Join(dir, "*"), filepath.Join(base, "old", "a*")} {
		if _, err := listing.glob([]string{other, pattern}); err != nil || listing.info != nil {
			t.Fatalf("glob %q should end the batch, got %v, %v", other, listing.info, err)
		}
		check("a3", 1000000100)
	}
}

func TestExpandBatchedGlobErrors(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "data")
	for _, tc := range []struct{ pattern, want string }{
		{"missing*", "matched no files"},
		{"missing[", "bad glob"},
	} {
		got, err := Expand([]string{filepath.Join(dir, "a*"), filepath.Join(dir, tc.pattern)})
		if got != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("Expand with %q = %v, %v, want %q", tc.pattern, got, err, tc.want)
		}
	}
}

func TestEstimateTokens(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"", 0},
		{"1", 1},
		{"12345", 2},
		{"12345678", 2},
	} {
		if got := EstimateTokens(tc.in); got != tc.want {
			t.Errorf("EstimateTokens(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestChunkPacksSmallDocs(t *testing.T) {
	docs := []Document{
		{Path: "a", Content: "aaaa"},
		{Path: "b", Content: "bbbb"},
	}
	chunks := Chunk(docs, 1000)
	if len(chunks) != 1 {
		t.Fatalf("got %d chunks, want 1", len(chunks))
	}
	if !strings.Contains(chunks[0], "// file: a") || !strings.Contains(chunks[0], "// file: b") {
		t.Errorf("chunk missing file headers: %q", chunks[0])
	}
	if !strings.Contains(chunks[0], "aaaa") || !strings.Contains(chunks[0], "bbbb") {
		t.Errorf("chunk missing document content: %q", chunks[0])
	}
}

func TestChunkSplitsOversizedDoc(t *testing.T) {
	docs := []Document{{Path: "big", Content: strings.Repeat("x", 400)}}
	chunks := Chunk(docs, 25) // 100 chars/chunk => multiple chunks
	if len(chunks) < 2 {
		t.Fatalf("got %d chunks, want >= 2", len(chunks))
	}
}

func TestChunkEmptyDocs(t *testing.T) {
	if chunks := Chunk(nil, 1000); chunks != nil {
		t.Errorf("Chunk(nil) = %v, want nil", chunks)
	}
}

func TestChunkByteBoundaries(t *testing.T) {
	for _, doc := range []Document{
		{Path: "ab"},
		{Path: "long/path/é", Content: strings.Repeat("猫", 30)},
		{Path: "a", Content: strings.Repeat("x", 53)},
	} {
		body := "// file: " + doc.Path + "\n" + doc.Content + "\n"
		for tokens := 1; tokens <= 32; tokens++ {
			chunks := Chunk([]Document{doc}, tokens)
			if strings.Join(chunks, "") != body {
				t.Fatalf("path %q, budget %d: content changed", doc.Path, tokens)
			}
			for i, chunk := range chunks {
				want := min(4*tokens, len(body)-i*4*tokens)
				if len(chunk) != want || len(chunk) == 0 {
					t.Fatalf("path %q, budget %d: chunk %d has %d bytes, want %d", doc.Path, tokens, i, len(chunk), want)
				}
			}
		}
	}
}

func TestChunkDoesNotPackAroundOversizedDoc(t *testing.T) {
	small := Document{Path: "s"}
	big := Document{Path: "b", Content: strings.Repeat("x", 22)}
	got := Chunk([]Document{small, big, small, small}, 8)
	want := []string{"// file: s\n\n", "// file: b\n" + strings.Repeat("x", 21), "x\n", "// file: s\n\n// file: s\n\n"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
