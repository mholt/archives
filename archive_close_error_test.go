package archives_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/mholt/archives"
)

type rejectFinalWrite struct {
	err   error
	calls int
}

func (w *rejectFinalWrite) Write([]byte) (int, error) {
	w.calls++
	return 0, w.err
}

type rejectInsertWrite struct {
	*bytes.Reader
	err   error
	calls int
}

func (w *rejectInsertWrite) Write([]byte) (int, error) {
	w.calls++
	return 0, w.err
}

func TestTarArchiveReportsFinalizationError(t *testing.T) {
	ctx := context.Background()
	var good bytes.Buffer
	if err := (archives.Tar{}).Archive(ctx, &good, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := tar.NewReader(&good).Next(); err != io.EOF {
		t.Fatalf("empty TAR control: got %v, want EOF", err)
	}

	for _, async := range []bool{false, true} {
		t.Run(map[bool]string{false: "Archive", true: "ArchiveAsync"}[async], func(t *testing.T) {
			writeErr := errors.New("final archive write rejected")
			output := &rejectFinalWrite{err: writeErr}
			var err error
			if async {
				jobs := make(chan archives.ArchiveAsyncJob)
				close(jobs)
				err = (archives.Tar{}).ArchiveAsync(ctx, output, jobs)
			} else {
				err = (archives.Tar{}).Archive(ctx, output, nil)
			}
			if output.calls == 0 {
				t.Fatal("finalization never reached the output writer")
			}
			if !errors.Is(err, writeErr) {
				t.Fatalf("archive returned %v after finalization write failed; want %v", err, writeErr)
			}
		})
	}
}

func TestZipArchiveReportsFinalizationError(t *testing.T) {
	ctx := context.Background()
	var good bytes.Buffer
	if err := (archives.Zip{}).Archive(ctx, &good, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := zip.NewReader(bytes.NewReader(good.Bytes()), int64(good.Len())); err != nil {
		t.Fatalf("empty ZIP control: %v", err)
	}

	for _, async := range []bool{false, true} {
		t.Run(map[bool]string{false: "Archive", true: "ArchiveAsync"}[async], func(t *testing.T) {
			writeErr := errors.New("final archive write rejected")
			output := &rejectFinalWrite{err: writeErr}
			var err error
			if async {
				jobs := make(chan archives.ArchiveAsyncJob)
				close(jobs)
				err = (archives.Zip{}).ArchiveAsync(ctx, output, jobs)
			} else {
				err = (archives.Zip{}).Archive(ctx, output, nil)
			}
			if output.calls == 0 {
				t.Fatal("finalization never reached the output writer")
			}
			if !errors.Is(err, writeErr) {
				t.Fatalf("archive returned %v after finalization write failed; want %v", err, writeErr)
			}
		})
	}
}

func TestTarInsertReportsFinalizationError(t *testing.T) {
	var original bytes.Buffer
	if err := (archives.Tar{}).Archive(context.Background(), &original, nil); err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("insert trailer write rejected")
	stream := &rejectInsertWrite{Reader: bytes.NewReader(original.Bytes()), err: writeErr}
	err := (archives.Tar{}).Insert(context.Background(), stream, nil)
	if stream.calls == 0 {
		t.Fatal("insert finalization never reached the output writer")
	}
	if !errors.Is(err, writeErr) {
		t.Fatalf("insert returned %v after finalization write failed; want %v", err, writeErr)
	}
}

func TestZipInsertReportsFinalizationError(t *testing.T) {
	var original bytes.Buffer
	if err := (archives.Zip{}).Archive(context.Background(), &original, nil); err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("insert directory write rejected")
	stream := &rejectInsertWrite{Reader: bytes.NewReader(original.Bytes()), err: writeErr}
	err := (archives.Zip{}).Insert(context.Background(), stream, nil)
	if stream.calls == 0 {
		t.Fatal("insert finalization never reached the output writer")
	}
	if !errors.Is(err, writeErr) {
		t.Fatalf("insert returned %v after finalization write failed; want %v", err, writeErr)
	}
}

// budgetWriter accepts the first n bytes, then rejects every later write.
type budgetWriter struct {
	n   int
	err error
	buf bytes.Buffer
}

func (w *budgetWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.n {
		room := w.n - w.buf.Len()
		w.buf.Write(p[:room])
		return room, w.err
	}
	return w.buf.Write(p)
}

func TestCompressedArchiveReportsFinalizationError(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	name := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(name, bytes.Repeat([]byte("x"), 520), 0o600); err != nil {
		t.Fatal(err)
	}
	files, err := archives.FilesFromDisk(ctx, nil, map[string]string{name: "a.txt"})
	if err != nil {
		t.Fatal(err)
	}

	for _, archival := range []archives.Archival{archives.Tar{}, archives.Zip{}} {
		ca := archives.CompressedArchive{Compression: archives.Gz{}, Archival: archival}

		var full bytes.Buffer
		if err := ca.Archive(ctx, &full, files); err != nil {
			t.Fatalf("%T control: %v", archival, err)
		}

		for _, async := range []bool{false, true} {
			name := fmt.Sprintf("%T/%s", archival, map[bool]string{false: "Archive", true: "ArchiveAsync"}[async])
			t.Run(name, func(t *testing.T) {
				writeErr := errors.New("compressed write rejected")
				output := &budgetWriter{n: full.Len() - 1, err: writeErr}
				var err error
				if async {
					jobs := make(chan archives.ArchiveAsyncJob, len(files))
					results := make(chan error, len(files))
					for _, f := range files {
						jobs <- archives.ArchiveAsyncJob{File: f, Result: results}
					}
					close(jobs)
					err = ca.ArchiveAsync(ctx, output, jobs)
				} else {
					err = ca.Archive(ctx, output, files)
				}
				if !errors.Is(err, writeErr) {
					t.Fatalf("got %v after the compressor's final write failed; want %v", err, writeErr)
				}
			})
		}
	}
}

func TestArchiveKeepsEarlierErrorWhenFinalizationFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	files := []archives.FileInfo{{NameInArchive: "a.txt"}}

	for _, archival := range []archives.Archiver{archives.Tar{}, archives.Zip{}} {
		t.Run(fmt.Sprintf("%T", archival), func(t *testing.T) {
			output := &rejectFinalWrite{err: errors.New("final archive write rejected")}
			err := archival.Archive(ctx, output, files)
			if output.calls == 0 {
				t.Fatal("finalization never reached the output writer")
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v; want the earlier context.Canceled kept over the finalization error", err)
			}
		})
	}
}
