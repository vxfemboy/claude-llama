package files

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

func TestGuardReadAllWithinRoot(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "hello")

	g, err := NewGuard(dir)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := g.ReadAll([]string{filepath.Join(dir, "a.txt")})
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].Content != "hello" {
		t.Fatalf("ReadAll = %+v", docs)
	}
}

func TestGuardRejectsOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.txt"), "x")

	g, err := NewGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.ReadAll([]string{filepath.Join(outside, "secret.txt")})
	if err == nil {
		t.Fatal("expected error reading outside workspace root")
	}
}

func TestGuardRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "target.txt"), "secret")
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(filepath.Join(outside, "target.txt"), link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	g, err := NewGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.ReadAll([]string{link})
	if err == nil {
		t.Fatal("expected error for symlink escaping workspace root")
	}
}

func TestGuardDeniesSensitivePaths(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".env"), "SECRET=1")

	g, err := NewGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.ReadAll([]string{filepath.Join(root, ".env")})
	if err == nil {
		t.Fatal("expected .env to be denied")
	}
}

func TestGuardDeniesSensitivePathsNested(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "project", ".git", "config"), "x")

	g, err := NewGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.ReadAll([]string{filepath.Join(root, "project", ".git", "config")})
	if err == nil {
		t.Fatal("expected nested .git/config to be denied")
	}
}

func TestIsBinaryBoundary(t *testing.T) {
	filler := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = 'a'
		}
		return b
	}
	// NUL within the first 512 bytes => binary.
	within := filler(600)
	within[100] = 0x00
	if !isBinary(within) {
		t.Error("expected NUL at byte 100 to be detected as binary")
	}
	// NUL only after the first 512 bytes => not detected (documented heuristic limit).
	after := filler(600)
	after[513] = 0x00
	if isBinary(after) {
		t.Error("expected NUL at byte 513 to be outside the 512-byte scan window")
	}
}

func TestGuardSkipsBinaryFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "text.txt"), "readable")
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0x00, 0x01, 0x02, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}

	g, err := NewGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := g.ReadAll([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].Content != "readable" {
		t.Fatalf("expected only the text file, got %+v", docs)
	}
}

func TestGuardBinaryWindow(t *testing.T) {
	root := t.TempDir()
	guard, err := NewGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.Repeat("x", 512)
	for _, tc := range []struct {
		name, content string
		binary        bool
	}{
		{"empty", "", false},
		{"exact", prefix, false},
		{"last byte", prefix[:511] + "\x00tail", true},
		{"past window", prefix + "\x00" + strings.Repeat("z", 64<<10), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, "document")
			writeFile(t, path, tc.content)
			docs, err := guard.ReadAll([]string{path})
			if err != nil {
				t.Fatal(err)
			}
			if tc.binary {
				if len(docs) != 0 {
					t.Fatal("binary retained")
				}
			} else if len(docs) != 1 || docs[0].Path != path || docs[0].Content != tc.content {
				t.Fatal("text changed")
			}
		})
	}
}

type shortFile struct {
	fs.File
	r io.Reader
}

func (f shortFile) Read(p []byte) (int, error) { return f.r.Read(p) }

func TestReadTextShrunkFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "shrunk")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Truncate(4096); err != nil {
		t.Fatal(err)
	}

	want := strings.Repeat("x", 512)
	got, binary, err := readText(shortFile{f, strings.NewReader(want)})
	if err != nil || binary || got != want {
		t.Fatalf("readText returned %d bytes, binary=%t, err=%v", len(got), binary, err)
	}
}

func TestReadTextShortReads(t *testing.T) {
	// The backing file reports size zero even when the reader has data.
	f, err := os.CreateTemp(t.TempDir(), "empty")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	failure := errors.New("read failed")
	prefix := strings.Repeat("x", 512)
	t.Run("full sample with error", func(t *testing.T) {
		r := iotest.DataErrReader(io.MultiReader(strings.NewReader(prefix[:511]+"\x00"), iotest.ErrReader(failure)))
		got, binary, err := readText(shortFile{f, r})
		if !errors.Is(err, failure) || binary || got != "" {
			t.Fatalf("readText = %q, %t, %v", got, binary, err)
		}
	})
	for _, tc := range []struct {
		name, body string
		binary     bool
		wantErr    error
	}{
		{"prefix failure", "short", false, failure},
		{"tail failure", prefix + "tail", false, failure},
		{"binary never reads tail", prefix[:511] + "\x00", true, nil},
		{"unknown size", prefix + "tail", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := iotest.OneByteReader(strings.NewReader(tc.body))
			if tc.wantErr != nil || tc.binary {
				r = io.MultiReader(r, iotest.ErrReader(failure))
			}
			got, binary, err := readText(shortFile{f, r})
			if !errors.Is(err, tc.wantErr) || binary != tc.binary {
				t.Fatalf("binary=%t, err=%v", binary, err)
			}
			if tc.wantErr == nil && !tc.binary && got != tc.body {
				t.Fatal("text changed")
			}
			if (tc.wantErr != nil || tc.binary) && got != "" {
				t.Fatal("partial content returned")
			}
		})
	}
}

func TestGuardReadFailureIsAtomic(t *testing.T) {
	root := t.TempDir()
	guard, err := NewGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	checkFailure := func(t *testing.T, dir, path, op string) {
		t.Helper()
		writeFile(t, filepath.Join(dir, "a.txt"), "first")
		docs, err := guard.ReadAll([]string{dir})
		var cause *os.PathError
		if docs != nil || !errors.As(err, &cause) || cause.Op != op || !strings.HasPrefix(err.Error(), fmt.Sprintf("read %q: ", path)) {
			t.Fatalf("ReadAll = %+v, %v; want no documents and a labelled %s error for %q", docs, err, op, path)
		}
	}
	t.Run("open", func(t *testing.T) {
		path := filepath.Join(root, "b.txt")
		if err := os.WriteFile(path, []byte("unreadable"), 0); err != nil {
			t.Fatal(err)
		}
		if f, err := os.Open(path); err == nil {
			_ = f.Close()
			t.Skip("current user can read files with mode 000")
		}
		checkFailure(t, root, path, "open")
	})
	t.Run("read", func(t *testing.T) {
		dir := filepath.Join(root, "walk")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "b")
		target := filepath.Join(root, "target")
		if err := os.Mkdir(target, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}
		checkFailure(t, dir, link, "read")
	})
}
