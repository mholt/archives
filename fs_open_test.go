package archives

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"testing"
)

// closeTracker is a no-op compression that counts how many readers are open.
type closeTracker struct {
	Gz
	open *int
}

func (c closeTracker) OpenReader(r io.Reader) (io.ReadCloser, error) {
	*c.open++
	return trackedReader{r, c.open}, nil
}

type trackedReader struct {
	io.Reader
	open *int
}

func (r trackedReader) Close() error {
	*r.open--
	return nil
}

func TestArchiveFS_OpenClosesDecompressor(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, hdr := range []*tar.Header{
		{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "dir/file", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
	} {
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Size > 0 {
			if _, err := tw.Write([]byte("ok")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	for _, tc := range []struct {
		name    string
		open    string
		ctx     context.Context
		wantErr error
		want    int // readers left open until the returned file is closed
	}{
		{name: "regular file", open: "dir/file", want: 1},
		{name: "directory", open: "dir"},
		{name: "missing file", open: "nope", wantErr: fs.ErrNotExist},
		{name: "extraction error", open: "dir/file", ctx: canceled, wantErr: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var open int
			fsys := &ArchiveFS{
				Stream:  io.NewSectionReader(bytes.NewReader(buf.Bytes()), 0, int64(buf.Len())),
				Format:  CompressedArchive{Extraction: Tar{}, Compression: closeTracker{open: &open}},
				Context: tc.ctx,
			}
			file, err := fsys.Open(tc.open)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got error %v, want %v", err, tc.wantErr)
			}
			if open != tc.want {
				t.Errorf("%d readers open after Open, want %d", open, tc.want)
			}
			if err != nil {
				return
			}
			if tc.want > 0 {
				if data, err := io.ReadAll(file); err != nil || string(data) != "ok" {
					t.Errorf("read %q, %v; want ok", data, err)
				}
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			if open != 0 {
				t.Errorf("%d readers open after Close, want 0", open)
			}
		})
	}
}
