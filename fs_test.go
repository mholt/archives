package archives

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
)

func TestPathWithoutTopDir(t *testing.T) {
	for i, tc := range []struct {
		input, expect string
	}{
		{
			input:  "a/b/c",
			expect: "b/c",
		},
		{
			input:  "b/c",
			expect: "c",
		},
		{
			input:  "c",
			expect: "c",
		},
		{
			input:  "",
			expect: "",
		},
	} {
		if actual := pathWithoutTopDir(tc.input); actual != tc.expect {
			t.Errorf("Test %d (input=%s): Expected '%s' but got '%s'", i, tc.input, tc.expect, actual)
		}
	}
}

func TestSplitPath(t *testing.T) {
	d := DeepFS{}
	for i, testCase := range []struct {
		input, expectedReal, expectedInner string
	}{
		{
			input:         "/",
			expectedReal:  "/",
			expectedInner: "",
		},
		{
			input:         "foo",
			expectedReal:  "foo",
			expectedInner: "",
		},
		{
			input:         "foo/bar",
			expectedReal:  filepath.Join("foo", "bar"),
			expectedInner: "",
		},
		{
			input:         "foo.zip",
			expectedReal:  filepath.Join("foo.zip"),
			expectedInner: ".",
		},
		{
			input:         "foo.zip/a",
			expectedReal:  "foo.zip",
			expectedInner: "a",
		},
		{
			input:         "foo.zip/a/b",
			expectedReal:  "foo.zip",
			expectedInner: "a/b",
		},
		{
			input:         "a/b/foobar.zip/c",
			expectedReal:  filepath.Join("a", "b", "foobar.zip"),
			expectedInner: "c",
		},
		{
			input:         "a/foo.zip/b/test.tar",
			expectedReal:  filepath.Join("a", "foo.zip"),
			expectedInner: "b/test.tar",
		},
		{
			input:         "a/foo.zip/b/test.tar/c",
			expectedReal:  filepath.Join("a", "foo.zip"),
			expectedInner: "b/test.tar/c",
		},
	} {
		actualReal, actualInner := d.SplitPath(testCase.input)
		if actualReal != testCase.expectedReal {
			t.Errorf("Test %d (input=%q): expected real path %q but got %q", i, testCase.input, testCase.expectedReal, actualReal)
		}
		if actualInner != testCase.expectedInner {
			t.Errorf("Test %d (input=%q): expected inner path %q but got %q", i, testCase.input, testCase.expectedInner, actualInner)
		}
	}
}

func TestPathContainsArchive(t *testing.T) {
	for i, testCase := range []struct {
		input    string
		expected bool
	}{
		{
			input:    "",
			expected: false,
		},
		{
			input:    "foo",
			expected: false,
		},
		{
			input:    "foo.zip",
			expected: true,
		},
		{
			input:    "a/b/c.tar.gz",
			expected: true,
		},
		{
			input:    "a/b/c.tar.gz/d",
			expected: true,
		},
		{
			input:    "a/b/c.txt",
			expected: false,
		},
	} {
		actual := PathContainsArchive(testCase.input)
		if actual != testCase.expected {
			t.Errorf("Test %d (input=%q): expected %v but got %v", i, testCase.input, testCase.expected, actual)
		}
	}
}

var (
	//go:embed testdata/test.zip
	testZIP []byte
	//go:embed testdata/unordered.zip
	unorderZip []byte
)

func TestSelfTar(t *testing.T) {
	fn := "testdata/self-tar.tar"
	fh, err := os.Open(fn)
	if err != nil {
		t.Errorf("Could not load test tar: %v", fn)
	}
	fstat, err := os.Stat(fn)
	if err != nil {
		t.Errorf("Could not stat test tar: %v", fn)
	}
	fsys := &ArchiveFS{
		Stream: io.NewSectionReader(fh, 0, fstat.Size()),
		Format: Tar{},
	}
	var count int
	err = fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if count > 10 {
			t.Error("walking test tar appears to be recursing in error")
			return fmt.Errorf("recursing tar: %v", fn)
		}
		count++
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

func ExampleArchiveFS_Stream() {
	fsys := &ArchiveFS{
		Stream: io.NewSectionReader(bytes.NewReader(testZIP), 0, int64(len(testZIP))),
		Format: Zip{},
	}
	// You can serve the contents in a web server:
	http.Handle("/static", http.StripPrefix("/static",
		http.FileServer(http.FS(fsys))))

	// Or read the files using fs functions:
	dis, err := fsys.ReadDir(".")
	if err != nil {
		log.Fatal(err)
	}
	for _, di := range dis {
		fmt.Println(di.Name())
		b, err := fs.ReadFile(fsys, path.Join(".", di.Name()))
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(bytes.Contains(b, []byte("granted")))
	}
	// Output:
	// LICENSE
	// true
}

func TestArchiveFS_ReadDir(t *testing.T) {
	for _, tc := range []struct {
		name    string
		archive *ArchiveFS
		want    map[string][]string
	}{
		{
			name: "test.zip",
			archive: &ArchiveFS{
				Stream: io.NewSectionReader(bytes.NewReader(testZIP), 0, int64(len(testZIP))),
				Format: Zip{},
			},
			// unzip -l testdata/test.zip
			want: map[string][]string{
				".": {"LICENSE"},
			},
		},
		{
			name: "unordered.zip",
			archive: &ArchiveFS{
				Stream: io.NewSectionReader(bytes.NewReader(unorderZip), 0, int64(len(unorderZip))),
				Format: Zip{},
			},
			// unzip -l testdata/unordered.zip, note entry 1/1 and 1/2 are separated by contents of directory 2
			want: map[string][]string{
				".": {"1", "2"},
				"1": {"1", "2"},
				"2": {"1"},
			},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fsys := tc.archive
			for baseDir, wantLS := range tc.want {
				t.Run(fmt.Sprintf("ReadDir(%q)", baseDir), func(t *testing.T) {
					dis, err := fsys.ReadDir(baseDir)
					if err != nil {
						t.Error(err)
					}

					dirs := []string{}
					for _, di := range dis {
						dirs = append(dirs, di.Name())
					}

					// Stabilize the sort order
					sort.Strings(dirs)

					if !reflect.DeepEqual(wantLS, dirs) {
						t.Errorf("ReadDir() got: %v, want: %v", dirs, wantLS)
					}
				})

				// Uncomment to reproduce https://github.com/mholt/archiver/issues/340.
				t.Run(fmt.Sprintf("Open(%s)", baseDir), func(t *testing.T) {
					f, err := fsys.Open(baseDir)
					if err != nil {
						t.Errorf("fsys.Open(%q): %#v %s", baseDir, err, err)
						return
					}

					rdf, ok := f.(fs.ReadDirFile)
					if !ok {
						t.Errorf("fsys.Open(%q) did not return a fs.ReadDirFile, got: %#v", baseDir, f)
					}

					dis, err := rdf.ReadDir(-1)
					if err != nil {
						t.Error(err)
					}

					dirs := []string{}
					for _, di := range dis {
						dirs = append(dirs, di.Name())
					}

					// Stabilize the sort order
					sort.Strings(dirs)

					if !reflect.DeepEqual(wantLS, dirs) {
						t.Errorf("Open().ReadDir(-1) got: %v, want: %v", dirs, wantLS)
					}
				})
			}
		})
	}
}

func TestArchiveFS_Sub(t *testing.T) {
	fsys := &ArchiveFS{
		Stream: io.NewSectionReader(bytes.NewReader(unorderZip), 0, int64(len(unorderZip))),
		Format: Zip{},
	}

	sub, err := fsys.Sub("2")
	if err != nil {
		t.Fatalf("Sub(%q): %v", "2", err)
	}

	// Sub must not mutate the receiver.
	if fsys.Prefix != "" {
		t.Errorf("Sub mutated receiver Prefix, got %q want %q", fsys.Prefix, "")
	}

	got, err := fs.ReadDir(sub, ".")
	if err != nil {
		t.Fatalf("ReadDir on sub: %v", err)
	}
	names := []string{}
	for _, e := range got {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	if want := []string{"1"}; !reflect.DeepEqual(names, want) {
		t.Errorf("ReadDir(sub, .) got %v want %v", names, want)
	}

	// The original FS must still see the full tree.
	root, err := fs.ReadDir(fsys, ".")
	if err != nil {
		t.Fatalf("ReadDir on original: %v", err)
	}
	rootNames := []string{}
	for _, e := range root {
		rootNames = append(rootNames, e.Name())
	}
	sort.Strings(rootNames)
	if want := []string{"1", "2"}; !reflect.DeepEqual(rootNames, want) {
		t.Errorf("ReadDir(fsys, .) got %v want %v", rootNames, want)
	}
}

func TestFileSystem(t *testing.T) {
	ctx := context.Background()
	filename := "testdata/test.zip"

	checkFS := func(t *testing.T, fsys fs.FS) {
		license, err := fsys.Open("LICENSE")
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(license)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) == 0 {
			t.Fatal("empty file")
		}
		err = license.Close()
		if err != nil {
			t.Fatal(err)
		}
	}

	t.Run("filename", func(t *testing.T) {
		fsys, err := FileSystem(ctx, filename, nil)
		if err != nil {
			t.Fatal(err)
		}
		checkFS(t, fsys)
	})

	t.Run("stream", func(t *testing.T) {
		f, err := os.Open(filename)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			err = f.Close()
			if err != nil {
				t.Error(err)
			}
		})
		fsys, err := FileSystem(ctx, "", f)
		if err != nil {
			t.Fatal(err)
		}
		checkFS(t, fsys)
	})

	t.Run("filename and stream", func(t *testing.T) {
		f, err := os.Open(filename)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			err = f.Close()
			if err != nil {
				t.Error(err)
			}
		})
		fsys, err := FileSystem(ctx, "test.zip", f)
		if err != nil {
			t.Fatal(err)
		}
		checkFS(t, fsys)
	})
}

func TestArchiveFS_ConcurrentAccess(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "unordered.zip")
	if err := os.WriteFile(zipPath, unorderZip, 0o644); err != nil {
		t.Fatal(err)
	}

	// Build a .tar.gz with the same tree to exercise compressed sequential archives too.
	tarGzFS := fstest.MapFS{
		"1/1": &fstest.MapFile{Data: []byte("one-one")},
		"1/2": &fstest.MapFile{Data: []byte("one-two")},
		"2/1": &fstest.MapFile{Data: []byte("two-one")},
	}
	tarGzFiles, err := FilesFromFS(context.Background(), tarGzFS, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var tarGzBuf bytes.Buffer
	tarGzFormat := CompressedArchive{
		Compression: Gz{},
		Archival:    Tar{},
		Extraction:  Tar{},
	}
	if err := tarGzFormat.Archive(context.Background(), &tarGzBuf, tarGzFiles); err != nil {
		t.Fatal(err)
	}
	tarGzBytes := tarGzBuf.Bytes()

	wantRoot := []string{"1", "2"}
	wantDir1 := []string{"1", "2"}
	wantDir2 := []string{"1"}
	wantWalk := []string{".", "1", "1/1", "1/2", "2", "2/1"}

	cases := []struct {
		name  string
		newFS func() *ArchiveFS
	}{
		{
			name: "zip stream",
			newFS: func() *ArchiveFS {
				return &ArchiveFS{
					Stream: io.NewSectionReader(bytes.NewReader(unorderZip), 0, int64(len(unorderZip))),
					Format: Zip{},
				}
			},
		},
		{
			name: "zip path",
			newFS: func() *ArchiveFS {
				return &ArchiveFS{
					Path:   zipPath,
					Format: Zip{},
				}
			},
		},
		{
			name: "tar.gz stream",
			newFS: func() *ArchiveFS {
				return &ArchiveFS{
					Stream: io.NewSectionReader(bytes.NewReader(tarGzBytes), 0, int64(len(tarGzBytes))),
					Format: tarGzFormat,
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for iter := range 10 {
				fsys := tc.newFS()
				const workers = 16
				start := make(chan struct{})
				var wg sync.WaitGroup
				errCh := make(chan error, workers)

				for i := range workers {
					wg.Add(1)
					go func(id int) {
						defer wg.Done()
						<-start

						switch id % 5 {
						case 0:
							entries, err := fsys.ReadDir(".")
							if err != nil {
								errCh <- fmt.Errorf("iter %d worker %d ReadDir(.): %w", iter, id, err)
								return
							}
							got := dirEntryNames(entries)
							if !reflect.DeepEqual(got, wantRoot) {
								errCh <- fmt.Errorf("iter %d worker %d ReadDir(.) = %v, want %v", iter, id, got, wantRoot)
								return
							}
							// Mutating the returned slice must not race with or corrupt the cache.
							if len(entries) > 0 {
								entries[0] = nil
							}
						case 1:
							root, err := fsys.Open(".")
							if err != nil {
								errCh <- fmt.Errorf("iter %d worker %d Open(.): %w", iter, id, err)
								return
							}
							root.Close()
							f, err := fsys.Open("1/1")
							if err != nil {
								errCh <- fmt.Errorf("iter %d worker %d Open(1/1): %w", iter, id, err)
								return
							}
							defer f.Close()
							if _, err := io.ReadAll(f); err != nil {
								errCh <- fmt.Errorf("iter %d worker %d ReadAll(1/1): %w", iter, id, err)
								return
							}
						case 2:
							info, err := fsys.Stat("1/2")
							if err != nil {
								errCh <- fmt.Errorf("iter %d worker %d Stat(1/2): %w", iter, id, err)
								return
							}
							if info.IsDir() {
								errCh <- fmt.Errorf("iter %d worker %d Stat(1/2): expected regular file", iter, id)
								return
							}
							dirInfo, err := fsys.Stat("1")
							if err != nil {
								errCh <- fmt.Errorf("iter %d worker %d Stat(1): %w", iter, id, err)
								return
							}
							if !dirInfo.IsDir() {
								errCh <- fmt.Errorf("iter %d worker %d Stat(1): expected dir", iter, id)
								return
							}
						case 3:
							sub, err := fsys.Sub("1")
							if err != nil {
								errCh <- fmt.Errorf("iter %d worker %d Sub(1): %w", iter, id, err)
								return
							}
							entries, err := fs.ReadDir(sub, ".")
							if err != nil {
								errCh <- fmt.Errorf("iter %d worker %d sub.ReadDir(.): %w", iter, id, err)
								return
							}
							got := dirEntryNames(entries)
							if !reflect.DeepEqual(got, wantDir1) {
								errCh <- fmt.Errorf("iter %d worker %d sub.ReadDir(.) = %v, want %v", iter, id, got, wantDir1)
								return
							}
						case 4:
							var walked []string
							err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
								if err != nil {
									return err
								}
								walked = append(walked, p)
								return nil
							})
							if err != nil {
								errCh <- fmt.Errorf("iter %d worker %d WalkDir: %w", iter, id, err)
								return
							}
							if !reflect.DeepEqual(walked, wantWalk) {
								errCh <- fmt.Errorf("iter %d worker %d WalkDir = %v, want %v", iter, id, walked, wantWalk)
								return
							}
							entries, err := fsys.ReadDir("2")
							if err != nil {
								errCh <- fmt.Errorf("iter %d worker %d ReadDir(2): %w", iter, id, err)
								return
							}
							got := dirEntryNames(entries)
							if !reflect.DeepEqual(got, wantDir2) {
								errCh <- fmt.Errorf("iter %d worker %d ReadDir(2) = %v, want %v", iter, id, got, wantDir2)
								return
							}
						}
					}(i)
				}

				close(start)
				wg.Wait()
				close(errCh)

				for err := range errCh {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestDeepFS_ConcurrentAccess(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "unordered.zip")
	if err := os.WriteFile(zipPath, unorderZip, 0o644); err != nil {
		t.Fatal(err)
	}

	wantWalk := []string{
		".",
		"unordered.zip",
		"unordered.zip/1",
		"unordered.zip/1/1",
		"unordered.zip/1/2",
		"unordered.zip/2",
		"unordered.zip/2/1",
	}

	for iter := range 10 {
		fsys := &DeepFS{Root: tmpDir}
		const workers = 16
		start := make(chan struct{})
		var wg sync.WaitGroup
		errCh := make(chan error, workers)

		for i := range workers {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				<-start

				switch id % 3 {
				case 0:
					var walked []string
					err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
						if err != nil {
							return err
						}
						walked = append(walked, p)
						return nil
					})
					if err != nil {
						errCh <- fmt.Errorf("iter %d worker %d WalkDir: %w", iter, id, err)
						return
					}
					if !reflect.DeepEqual(walked, wantWalk) {
						errCh <- fmt.Errorf("iter %d worker %d WalkDir = %v, want %v", iter, id, walked, wantWalk)
						return
					}
				case 1:
					f, err := fsys.Open("unordered.zip/1/1")
					if err != nil {
						errCh <- fmt.Errorf("iter %d worker %d Open: %w", iter, id, err)
						return
					}
					defer f.Close()
					if _, err := io.ReadAll(f); err != nil {
						errCh <- fmt.Errorf("iter %d worker %d ReadAll: %w", iter, id, err)
						return
					}
				case 2:
					info, err := fsys.Stat("unordered.zip/2/1")
					if err != nil {
						errCh <- fmt.Errorf("iter %d worker %d Stat: %w", iter, id, err)
						return
					}
					if info.IsDir() {
						errCh <- fmt.Errorf("iter %d worker %d Stat: expected file", iter, id)
						return
					}
				}
			}(i)
		}

		close(start)
		wg.Wait()
		close(errCh)

		for err := range errCh {
			t.Fatal(err)
		}
	}
}

type countingExtractor struct {
	Extractor
	calls   atomic.Int32
	failErr func(call int32) error
}

func (c *countingExtractor) Extract(ctx context.Context, sourceArchive io.Reader, handleFile FileHandler) error {
	call := c.calls.Add(1)
	if c.failErr != nil {
		if err := c.failErr(call); err != nil {
			return err
		}
	}
	return c.Extractor.Extract(ctx, sourceArchive, handleFile)
}

func TestArchiveFS_ReadDirSingleExtractAndErrorRecovery(t *testing.T) {
	t.Run("concurrent ReadDir extracts once", func(t *testing.T) {
		ext := &countingExtractor{Extractor: Zip{}}
		fsys := &ArchiveFS{
			Stream: io.NewSectionReader(bytes.NewReader(unorderZip), 0, int64(len(unorderZip))),
			Format: ext,
		}

		const workers = 16
		start := make(chan struct{})
		var wg sync.WaitGroup
		errCh := make(chan error, workers)

		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				entries, err := fsys.ReadDir(".")
				if err != nil {
					errCh <- err
					return
				}
				if got, want := dirEntryNames(entries), []string{"1", "2"}; !reflect.DeepEqual(got, want) {
					errCh <- fmt.Errorf("ReadDir(.) = %v, want %v", got, want)
				}
			}()
		}

		close(start)
		wg.Wait()
		close(errCh)

		for err := range errCh {
			t.Fatal(err)
		}
		if got := ext.calls.Load(); got != 1 {
			t.Fatalf("Extract called %d times, want 1", got)
		}
	})

	t.Run("Open root populates cache", func(t *testing.T) {
		ext := &countingExtractor{Extractor: Zip{}}
		fsys := &ArchiveFS{
			Stream: io.NewSectionReader(bytes.NewReader(unorderZip), 0, int64(len(unorderZip))),
			Format: ext,
		}

		f, err := fsys.Open(".")
		if err != nil {
			t.Fatalf("Open(.): %v", err)
		}
		f.Close()

		entries, err := fsys.ReadDir(".")
		if err != nil {
			t.Fatalf("ReadDir(.): %v", err)
		}
		if got, want := dirEntryNames(entries), []string{"1", "2"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("ReadDir(.) = %v, want %v", got, want)
		}
		if got := ext.calls.Load(); got != 1 {
			t.Fatalf("Extract called %d times, want 1", got)
		}
	})

	t.Run("failed ReadDir does not poison cache", func(t *testing.T) {
		wantErr := errors.New("transient extract failure")
		ext := &countingExtractor{
			Extractor: Zip{},
			failErr: func(call int32) error {
				if call == 1 {
					return wantErr
				}
				return nil
			},
		}
		fsys := &ArchiveFS{
			Stream: io.NewSectionReader(bytes.NewReader(unorderZip), 0, int64(len(unorderZip))),
			Format: ext,
		}

		if _, err := fsys.ReadDir("."); !errors.Is(err, wantErr) {
			t.Fatalf("first ReadDir(.) error = %v, want %v", err, wantErr)
		}

		entries, err := fsys.ReadDir(".")
		if err != nil {
			t.Fatalf("second ReadDir(.): %v", err)
		}
		if got, want := dirEntryNames(entries), []string{"1", "2"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("second ReadDir(.) = %v, want %v", got, want)
		}

		// ReadDir on a regular file must still return an error after indexing.
		if _, err := fsys.ReadDir("1/1"); err == nil {
			t.Fatalf("ReadDir(1/1) succeeded, want error")
		}
	})

	t.Run("empty archive", func(t *testing.T) {
		var emptyZip bytes.Buffer
		if err := (Zip{}).Archive(context.Background(), &emptyZip, nil); err != nil {
			t.Fatalf("creating empty zip: %v", err)
		}
		ext := &countingExtractor{Extractor: Zip{}}
		fsys := &ArchiveFS{
			Stream: io.NewSectionReader(bytes.NewReader(emptyZip.Bytes()), 0, int64(emptyZip.Len())),
			Format: ext,
		}

		entries, err := fsys.ReadDir(".")
		if err != nil {
			t.Fatalf("ReadDir(.): %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("ReadDir(.) = %v, want empty", entries)
		}

		// Second ReadDir should hit cache even for an empty archive.
		if _, err := fsys.ReadDir("."); err != nil {
			t.Fatalf("second ReadDir(.): %v", err)
		}
		if got := ext.calls.Load(); got != 1 {
			t.Fatalf("Extract called %d times for empty archive, want 1", got)
		}

		// Open(".") should still work on an indexed empty archive.
		f, err := fsys.Open(".")
		if err != nil {
			t.Fatalf("Open(.): %v", err)
		}
		f.Close()

		// Non-existent file must return fs.ErrNotExist.
		if _, err := fsys.Open("missing"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Open(missing) error = %v, want fs.ErrNotExist", err)
		}
	})
}

func dirEntryNames(entries []fs.DirEntry) []string {
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names
}
