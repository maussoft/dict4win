// Package store keeps the files of the speech engines: downloaded on first
// use into the cache folder of the user (%LOCALAPPDATA%\dict4win on
// Windows), one folder per engine.
//
// dict4win can run with the rights of an administrator while this folder
// belongs to the user, so any program of the user could change a file in
// it. That is why the SHA-256 of a file, which the engine knows, is checked
// after the download and again each time the file is read.
package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/maussoft/dict4win/internal/speech"
)

// Dir returns the folder of an engine's files.
func Dir(e speech.Engine) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "dict4win", e.ID()), nil
}

// Missing returns the files that are not downloaded yet, or not whole.
func Missing(dir string, files []speech.File) []speech.File {
	var missing []speech.File
	for _, f := range files {
		if st, err := os.Stat(filepath.Join(dir, f.Name)); err != nil || st.Size() != f.Size {
			missing = append(missing, f)
		}
	}
	return missing
}

// Size adds up the sizes of files.
func Size(files []speech.File) int64 {
	var n int64
	for _, f := range files {
		n += f.Size
	}
	return n
}

// UserAgent is sent with the downloads.
var UserAgent = "dict4win"

// Download gets files into dir. progress, if not nil, gets the bytes done of
// the total of all files.
func Download(ctx context.Context, dir string, files []speech.File, progress func(done, total int64)) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	total, done := Size(files), int64(0)
	for _, f := range files {
		err := download(ctx, dir, f, func(n int64) {
			if progress != nil {
				progress(done+n, total)
			}
		})
		if err != nil {
			return fmt.Errorf("download %s: %w", f.Name, err)
		}
		done += f.Size
	}
	return nil
}

var client = &http.Client{Timeout: 30 * time.Minute}

func download(ctx context.Context, dir string, f speech.File, progress func(int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", f.URL, resp.Status)
	}
	tmp, err := os.CreateTemp(dir, f.Name+".*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // after the rename there is nothing left to remove
	h := sha256.New()
	var n int64
	buf := make([]byte, 256<<10)
	for {
		m, rerr := resp.Body.Read(buf)
		if m > 0 {
			if n+int64(m) > f.Size {
				tmp.Close()
				return errors.New("larger than expected")
			}
			if _, err := tmp.Write(buf[:m]); err != nil {
				tmp.Close()
				return err
			}
			h.Write(buf[:m])
			n += int64(m)
			progress(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			tmp.Close()
			return rerr
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if n != f.Size {
		return fmt.Errorf("got %d bytes, expected %d", n, f.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != f.SHA256 {
		return fmt.Errorf("SHA-256 %s, expected %s", got, f.SHA256)
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, f.Name))
}

// Read reads a downloaded file and checks it.
func Read(dir string, f speech.File) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(dir, f.Name))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != f.SHA256 {
		return nil, fmt.Errorf("%s was changed after the download; delete it to download it again", filepath.Join(dir, f.Name))
	}
	return b, nil
}

// Load reads the files of an engine for lang and loads the model. The files
// must be downloaded (see Missing).
func Load(ctx context.Context, e speech.Engine, lang string, opts speech.Options) (speech.Model, error) {
	dir, err := Dir(e)
	if err != nil {
		return nil, err
	}
	files, err := e.Files(lang)
	if err != nil {
		return nil, err
	}
	data := make(map[string][]byte, len(files))
	for _, f := range files {
		if data[f.Name], err = Read(dir, f); err != nil {
			return nil, err
		}
	}
	return e.Load(ctx, lang, data, opts)
}
