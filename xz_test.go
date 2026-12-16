package archives

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"testing"
	"testing/fstest"
)

// TestZipXzRoundTrip verifies that a zip archive written with XZ compression can
// be read back by this package, so a caller who chose ZipMethodXz does not end up
// with an archive nothing can open.
//
// This covers the zip writer in the archives package. xz.Writer writes its stream
// header as soon as it is created, and the zip writer creates a compressor before
// it writes the entry's local file header, so the XZ header landed at the front of
// the archive and every entry offset pointed at the wrong byte. The archive could
// not be extracted by this package, and archive/zip refused it as "not a valid
// zip file".
//
// The test writes one file with ZipMethodXz, checks that the archive starts with
// the zip local file header rather than an XZ stream header, and extracts the file
// again to compare its contents.
func TestZipXzRoundTrip(t *testing.T) {
	ctx := context.Background()
	fsys := fstest.MapFS{"hello.txt": {Data: []byte("hello, world")}}
	info, err := fs.Stat(fsys, "hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	files := []FileInfo{{
		FileInfo:      info,
		NameInArchive: "hello.txt",
		Open:          func() (fs.File, error) { return fsys.Open("hello.txt") },
	}}

	var buf bytes.Buffer
	z := Zip{Compression: ZipMethodXz}
	if err := z.Archive(ctx, &buf, files); err != nil {
		t.Fatalf("archiving: %v", err)
	}

	xzMagic := []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}
	if bytes.HasPrefix(buf.Bytes(), xzMagic) {
		t.Fatal("archive starts with an XZ stream header, so the zip data is behind it")
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte("PK\x03\x04")) {
		t.Fatalf("archive starts with % x, want the zip local file header", buf.Bytes()[:4])
	}

	var got bytes.Buffer
	err = z.Extract(ctx, bytes.NewReader(buf.Bytes()), func(_ context.Context, f FileInfo) error {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		_, err = io.Copy(&got, rc)
		return err
	})
	if err != nil {
		t.Fatalf("extracting: %v", err)
	}
	if got.String() != "hello, world" {
		t.Fatalf("extracted %q, want %q", got.String(), "hello, world")
	}
}
