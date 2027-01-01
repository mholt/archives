package archives

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"reflect"
	"strings"
	"testing"
)

func TestArchiveFS_ReadDirEntryOrder(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, hdr := range []tar.Header{
		{Name: "z", Mode: 0600},
		{Name: "c/leaf", Mode: 0600},
		{Name: "b/leaf", Mode: 0600},
		{Name: "c/", Typeflag: tar.TypeDir, Mode: 0750},
		{Name: "a/", Typeflag: tar.TypeDir, Mode: 0700},
		{Name: "a/leaf", Mode: 0600},
		{Name: "c/other", Mode: 0600},
		{Name: "z", Mode: 0644},
	} {
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	fsys := &ArchiveFS{
		Stream: io.NewSectionReader(bytes.NewReader(buf.Bytes()), 0, int64(buf.Len())),
		Format: Tar{},
	}
	for _, dir := range []string{".", "a", "b", "c", "."} {
		entries, err := fsys.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		want := map[string][]string{
			".": {"a", "b", "c", "z"},
			"a": {"leaf"},
			"b": {"leaf"},
			"c": {"leaf", "other"},
		}[dir]
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("ReadDir(%q) = %v, want %v", dir, names, want)
		}
		if dir == "." {
			for i, mode := range []fs.FileMode{fs.ModeDir | 0700, fs.ModeDir, fs.ModeDir | 0750, 0644} {
				info, err := entries[i].Info()
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode() != mode {
					t.Errorf("%s mode = %v, want %v", info.Name(), info.Mode(), mode)
				}
			}
		}
	}
}

func TestArchiveFS_CleanEntryNames(t *testing.T) {
	for _, tc := range []struct {
		entry string
		want  []string
	}{
		{entry: "a/./", want: []string{".", "a"}},
		{entry: "outer/a/./", want: []string{".", "outer", "outer/a"}},
		{entry: "a/b/../", want: []string{".", "a"}},
		{entry: "./", want: []string{"."}},
	} {
		t.Run(tc.entry, func(t *testing.T) {
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			if _, err := zw.Create(tc.entry); err != nil {
				t.Fatal(err)
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			fsys, err := FileSystem(t.Context(), "input.zip", bytes.NewReader(buf.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			// Check both the initial index and subsequent cached walks.
			for range 2 {
				var got []string
				err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
					if err != nil {
						return err
					}
					got = append(got, name)
					if len(got) > len(tc.want) {
						return fmt.Errorf("walk revisited a directory: %v", got)
					}
					info, err := d.Info()
					if err != nil {
						return err
					}
					if d.Name() != path.Base(name) || info.Name() != d.Name() {
						return fmt.Errorf("inconsistent names at %q: entry %q, info %q", name, d.Name(), info.Name())
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("walk got %v, want %v", got, tc.want)
				}
			}
			files, err := FilesFromFS(t.Context(), fsys, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, file := range files {
				got = append(got, file.NameInArchive)
			}
			if !reflect.DeepEqual(got, tc.want[1:]) {
				t.Fatalf("FilesFromFS got %v, want %v", got, tc.want[1:])
			}
		})
	}
}

func TestArchiveFS_ReadDirDepthLimit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		path   string
		reject bool
	}{
		{name: "at limit", path: strings.Repeat("d/", 1023) + "f"},
		{name: "over limit", path: strings.Repeat("d/", 1024) + "f", reject: true},
		{name: "cleaned depth", path: "d/" + strings.Repeat("./", 1024) + "f"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			tw := tar.NewWriter(&buf)
			for _, name := range []string{"safe", tc.path} {
				if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: 2, Format: tar.FormatGNU}); err != nil {
					t.Fatal(err)
				}
				if _, err := tw.Write([]byte("ok")); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			fsys := &ArchiveFS{
				Stream: io.NewSectionReader(bytes.NewReader(buf.Bytes()), 0, int64(buf.Len())),
				Format: Tar{},
			}
			// A failed indexing attempt must not expose a partial cached listing.
			for i := 0; i < 2; i++ {
				entries, err := fsys.ReadDir(".")
				if tc.reject {
					if !errors.Is(err, fs.ErrInvalid) {
						t.Fatalf("ReadDir attempt %d: got %v, want fs.ErrInvalid", i, err)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				var names []string
				for _, entry := range entries {
					names = append(names, entry.Name())
				}
				if !reflect.DeepEqual(names, []string{"d", "safe"}) {
					t.Fatalf("root listing: got %v, want [d safe]", names)
				}
			}
			if !tc.reject {
				data, err := fs.ReadFile(fsys, path.Clean(tc.path))
				if err != nil || string(data) != "ok" {
					t.Fatalf("ReadFile: got %q, %v; want ok", data, err)
				}
			}
		})
	}
}
