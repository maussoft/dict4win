package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maussoft/dict4win/internal/speech"
)

func file(name, body string) speech.File {
	sum := sha256.Sum256([]byte(body))
	return speech.File{Name: name, URL: "/" + name, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}
}

func TestDownloadAndRead(t *testing.T) {
	served := map[string]string{"a.bin": "first file", "b.bin": strings.Repeat("x", 300000)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := served[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()
	at := func(f speech.File) speech.File { f.URL = srv.URL + f.URL; return f }

	dir := t.TempDir()
	files := []speech.File{at(file("a.bin", "first file")), at(file("b.bin", strings.Repeat("x", 300000)))}
	if got := Missing(dir, files); len(got) != 2 {
		t.Fatalf("missing %v", got)
	}
	var last, total int64
	if err := Download(context.Background(), dir, files, func(d, t int64) { last, total = d, t }); err != nil {
		t.Fatal(err)
	}
	if last != total || total != Size(files) {
		t.Errorf("progress %d of %d, want %d", last, total, Size(files))
	}
	if got := Missing(dir, files); len(got) != 0 {
		t.Fatalf("still missing %v", got)
	}
	if b, err := Read(dir, files[0]); err != nil || string(b) != "first file" {
		t.Fatalf("read %q %v", b, err)
	}

	// A file that was changed after the download is not read.
	os.WriteFile(filepath.Join(dir, "a.bin"), []byte("first fil3"), 0o644)
	if _, err := Read(dir, files[0]); err == nil {
		t.Fatal("changed file was read")
	}

	// A download that is not what was expected is not kept.
	bad := at(file("a.bin", "something else"))
	bad.Name = "c.bin"
	if err := Download(context.Background(), dir, []speech.File{bad}, nil); err == nil {
		t.Fatal("wrong file was accepted")
	}
	short := at(file("a.bin", "first file"))
	short.Name, short.Size = "d.bin", 4
	if err := Download(context.Background(), dir, []speech.File{short}, nil); err == nil {
		t.Fatal("file larger than expected was accepted")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "a.bin" && e.Name() != "b.bin" {
			t.Errorf("left behind: %s", e.Name())
		}
	}
}
