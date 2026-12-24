package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func TestSource(t *testing.T) {
	e := testenv.New(t)
	path := filepath.Join(e.Root, "bin", "cross-ping")
	for _, c := range []struct {
		path    string
		marked  bool
		version string
		want    installation
	}{
		{path, true, "0.1.2", archiveInstall},
		{path, false, "0.1.2", goInstall},
		{path, false, "0.0.0-dev", unknownInstall},
		{filepath.Join(e.Root, "bin", "renamed"), true, "0.1.2", unknownInstall},
		{filepath.Join(e.Root, "node_modules", "other", "bin", "cross-ping"), true, "0.1.2", unknownInstall},
	} {
		if got := detect(c.path, c.marked, c.version, "v"+c.version); got != c.want {
			t.Errorf("%s: %v", c.path, got)
		}
	}
	for _, prefix := range []string{"node_modules", "project with spaces/node_modules/.pnpm/dep/node_modules", "unpacked"} {
		root := filepath.Join(e.Root, prefix, "cross-ping-darwin-arm64")
		if err := os.MkdirAll(filepath.Join(root, "bin"), 0700); err != nil {
			t.Fatal(err)
		}
		binary := filepath.Join(root, "bin", "cross-ping")
		write(t, binary, []byte("fixture"))
		manifest := filepath.Join(root, "package.json")
		write(t, manifest, []byte(fmt.Sprintf(`{"name":"cross-ping-darwin-arm64","version":"0.1.2","sha256":"%x"}`, sha256.Sum256([]byte("fixture")))))
		if got := detect(binary, true, "0.1.2", ""); got != npmInstall {
			t.Fatal(got)
		}
		write(t, manifest, []byte("{"))
		if got := detect(binary, true, "0.1.2", ""); got == archiveInstall {
			t.Fatal("damaged package treated as native")
		}
	}
}

func write(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
}
func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func TestCheckAndGuidance(t *testing.T) {
	for _, x := range []struct {
		current, latest string
		method          installation
		check           bool
		want            string
	}{
		{"0.1.9", "0.1.10", archiveInstall, true, "available"},
		{"0.1.10", "0.1.9", archiveInstall, false, "newer"},
		{"0.1.9", "0.1.9", archiveInstall, false, "up to date"},
		{"0.1.9", "0.2.0", npmInstall, false, "npm install"},
		{"0.1.9", "0.2.0", goInstall, false, "go install"},
		{"0.1.9", "0.2.0", unknownInstall, false, "releases"},
		{"0.0.0-dev", "0.2.0", unknownInstall, false, "development"},
	} {
		t.Run(x.want, func(t *testing.T) {
			e := testenv.New(t)
			binary := filepath.Join(e.Root, "cross-ping")
			write(t, binary, []byte("original"))
			var out bytes.Buffer
			count := 0
			c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				count++
				if r.URL.String() != latestURL {
					t.Fatalf("unexpected download: %s", r.URL.Path)
				}
				return response(fmt.Sprintf(`{"tag_name":"v%s"}`, x.latest)), nil
			})}
			if err := run(t.Context(), c, binary, x.current, x.method, x.check, &out, nil); err != nil || !strings.Contains(out.String(), x.want) || count != 1 {
				t.Fatal(err, out.String(), count)
			}
			if read(t, binary) != "original" {
				t.Fatal("changed program")
			}
			if _, err := os.Stat(e.CrossPingHome); !os.IsNotExist(err) {
				t.Fatal("created state")
			}
		})
	}
}
func response(s string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(s))}
}
func pack(t *testing.T, windows bool, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	body := []byte("new contents")
	if windows {
		w := zip.NewWriter(&b)
		for _, name := range names {
			f, err := w.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write(body); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gz := gzip.NewWriter(&b)
		w := tar.NewWriter(gz)
		for _, name := range names {
			if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(body))}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(body); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return b.Bytes()
}
func TestArchives(t *testing.T) {
	testenv.New(t)
	for _, windows := range []bool{true, false} {
		name := "cross-ping"
		if windows {
			name += ".exe"
		}
		data := pack(t, windows, name, "LICENSE", "THIRD_PARTY_NOTICES.txt")
		got, err := extract(data, windows)
		if err != nil || string(got) != "new contents" {
			t.Fatal(err)
		}
		for _, bad := range [][]byte{data[:len(data)/2], pack(t, windows, "../"+name), pack(t, windows, name, name), pack(t, windows, name, "../escape"), pack(t, windows, "other")} {
			if _, err := extract(bad, windows); err == nil {
				t.Error("invalid archive accepted")
			}
		}
	}
}
func TestNativeUpdate(t *testing.T) {
	for _, mode := range []string{"success", "disabled", "checksum", "version", "enable", "changed", "locked", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			e := testenv.New(t)
			if mode != "disabled" {
				if err := store.SetEnabled(true, store.DefaultOptions()); err != nil {
					t.Fatal(err)
				}
			}
			binary := filepath.Join(e.Root, "cross-ping")
			write(t, binary, []byte("old"))
			name := "cross-ping"
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			payload := pack(t, runtime.GOOS == "windows", name)
			file := assetName("0.1.10")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case latestURL:
					return response(`{"tag_name":"v0.1.10"}`), nil
				case releases + "/download/v0.1.10/SHA256SUMS":
					digest := sha256.Sum256(payload)
					if mode == "checksum" {
						digest[0] ^= 1
					}
					return response(fmt.Sprintf("%x  %s\n", digest, file)), nil
				case releases + "/download/v0.1.10/" + file:
					if mode == "changed" {
						write(t, binary, []byte("external change"))
					}
					if mode == "cancel" {
						cancel()
					}
					return response(string(payload)), nil
				}
				t.Fatal(r.URL)
				return nil, nil
			})}
			if mode == "locked" {
				if err := os.Mkdir(binary+".update", 0700); err != nil {
					t.Fatal(err)
				}
			}
			var calls []string
			command := func(ctx context.Context, path, arg string) (string, error) {
				if path != binary || read(t, path) != "new contents" {
					t.Fatal("wrong command path")
				}
				calls = append(calls, arg)
				if mode == arg {
					return "", fmt.Errorf("failed %s", arg)
				}
				return "0.1.10", nil
			}
			var out bytes.Buffer
			err := run(ctx, c, binary, "0.1.9", archiveInstall, false, &out, command)
			if (err == nil) != (mode == "success" || mode == "disabled") {
				t.Fatal(mode, err)
			}
			want := "old"
			var expect []string
			switch mode {
			case "success", "enable":
				want = "new contents"
				expect = []string{"version", "enable"}
			case "version":
				expect = []string{"version"}
			case "disabled":
				want = "new contents"
				expect = []string{"version"}
			case "changed":
				want = "external change"
			}
			if read(t, binary) != want || !reflect.DeepEqual(calls, expect) {
				t.Fatal(calls, read(t, binary), err)
			}
		})
	}
}

func TestReleaseFailures(t *testing.T) {
	testenv.New(t)
	for _, doc := range []string{`{`, `{"tag_name":"v0.1.3","draft":true}`, `{"tag_name":"v0.1.3","prerelease":true}`, `{"tag_name":"v1.2.3/other"}`, `{"tag_name":"v1.0.0-rc.1"}`, `{"tag_name":"v01.0.3"}`, "limit", "offline"} {
		c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != latestURL {
				t.Fatal("unexpected download")
			}
			if doc == "offline" {
				return nil, fmt.Errorf("no network")
			}
			resp := response(doc)
			if doc == "limit" {
				resp.StatusCode = 429
			}
			return resp, nil
		})}
		if err := run(t.Context(), c, "", "0.1.2", archiveInstall, true, io.Discard, nil); err == nil {
			t.Fatalf("accepted %s", doc)
		}
	}
	withUser := url.URL{Scheme: "https", Host: "github.com", User: url.User("fixture")}
	for _, address := range []string{"http://github.com/x", "https://unrelated.example/x", "https://github.com:8080/x", withUser.String()} {
		req, err := http.NewRequest("GET", address, nil)
		if err != nil || redirect(req, nil) == nil {
			t.Fatal(address)
		}
	}
	if _, err := bounded(strings.NewReader("abc"), 2); err == nil {
		t.Fatal("oversized file")
	}
	if detect("cross-ping", false, "1.2.3", "(devel)") != unknownInstall {
		t.Fatal("unmarked release")
	}
}

func TestManifestAndLinks(t *testing.T) {
	testenv.New(t)
	data := []byte("binary")
	name := "release.zip"
	line := fmt.Sprintf("%x  %s\n", sha256.Sum256(data), name)
	if err := verify([]byte(line), name, data); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"", line + line, "invalid", strings.Replace(line, name, "other", 1)} {
		if verify([]byte(m), name, data) == nil {
			t.Error("ambiguous or missing checksum")
		}
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tarball := tar.NewWriter(gz)
	if err := tarball.WriteHeader(&tar.Header{Name: "cross-ping", Typeflag: tar.TypeSymlink, Linkname: "elsewhere", Mode: 0755}); err != nil {
		t.Fatal(err)
	}
	if err := tarball.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := extract(buf.Bytes(), false); err == nil {
		t.Fatal("accepted symbolic link")
	}
}

func TestMoveFailureRestoresOriginal(t *testing.T) {
	e := testenv.New(t)
	path := filepath.Join(e.Root, "program")
	backup := filepath.Join(e.Root, "previous")
	stage := filepath.Join(e.Root, "not-present")
	write(t, path, []byte("original"))
	for _, windows := range []bool{true, false} {
		if err := replace(path, stage, backup, windows); err == nil || read(t, path) != "original" {
			t.Fatal("did not restore original")
		}
		if _, err := os.Stat(backup); !os.IsNotExist(err) {
			t.Fatal("unexpected backup")
		}
	}
	write(t, stage, []byte("new"))
	if err := replace(path, stage, backup, true); err != nil || read(t, path) != "new" || read(t, backup) != "original" {
		t.Fatal("two-step replacement failed", err)
	}
}
