package archives

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestFileSystemStreamIsolation(t *testing.T) {
	upload := []byte("supplied stream, not the host file\n")
	secret := []byte("server-only data\n")
	for _, compressed := range []bool{false, true} {
		t.Run(fmt.Sprintf("compressed=%v", compressed), func(t *testing.T) {
			encode := func(data []byte) []byte {
				if !compressed {
					return data
				}
				var b bytes.Buffer
				w := gzip.NewWriter(&b)
				if _, err := w.Write(data); err != nil {
					t.Fatal(err)
				}
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
				return b.Bytes()
			}
			name := "host.txt"
			if compressed {
				name += ".gz"
			}
			host := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(host, encode(secret), 0600); err != nil {
				t.Fatal(err)
			}
			for _, hint := range []string{host, host + ".missing", "", "."} {
				t.Run("hint="+hint, func(t *testing.T) {
					raw := encode(upload)
					source := bytes.NewReader(raw)
					filesystem, err := FileSystem(context.Background(), hint, source)
					if err != nil {
						t.Fatal(err)
					}
					for i := 0; i < 2; i++ {
						got, err := fs.ReadFile(filesystem, ".")
						if err != nil {
							t.Fatal(err)
						}
						if !bytes.Equal(got, upload) {
							t.Fatalf("read %q, want uploaded data", got)
						}
					}
					a, err := filesystem.Open(".")
					if err != nil {
						t.Fatal(err)
					}
					defer a.Close()
					b, err := filesystem.Open(".")
					if err != nil {
						t.Fatal(err)
					}
					defer b.Close()
					first := make([]byte, 1)
					if _, err := io.ReadFull(a, first); err != nil {
						t.Fatal(err)
					}
					got, err := io.ReadAll(b)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(got, upload) {
						t.Fatalf("opens share a cursor: %q", got)
					}
					info, err := fs.Stat(filesystem, ".")
					if err != nil {
						t.Fatal(err)
					}
					if info.Size() != int64(len(raw)) || info.IsDir() || info.Name() != filepath.Base(hint) {
						t.Fatalf("metadata does not describe stream: %v", info)
					}
					entries, err := fs.ReadDir(filesystem, ".")
					if err != nil {
						t.Fatal(err)
					}
					if len(entries) != 1 || entries[0].Name() != filepath.Base(hint) || entries[0].IsDir() {
						t.Fatalf("directory entries do not describe stream: %v", entries)
					}
					// Closing any opened view must leave the caller-owned stream usable.
					if _, err := source.Seek(0, io.SeekStart); err != nil {
						t.Fatal(err)
					}
					original, err := io.ReadAll(source)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(original, raw) {
						t.Fatal("source contents changed")
					}
				})
			}
			// A filename without a stream must still access the explicitly selected disk file.
			filesystem, err := FileSystem(context.Background(), host, nil)
			if err != nil {
				t.Fatal(err)
			}
			got, err := fs.ReadFile(filesystem, ".")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, secret) {
				t.Fatalf("disk-only input read %q", got)
			}
		})
	}
}
