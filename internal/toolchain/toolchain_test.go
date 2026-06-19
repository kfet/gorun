package toolchain

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- helpers -------------------------------------------------------------

// tarItem describes one entry to pack into a test archive.
type tarItem struct {
	name     string
	typeflag byte
	mode     int64
	body     string
	linkname string
}

func makeTarGz(t *testing.T, items []tarItem) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, it := range items {
		hd := &tar.Header{Name: it.name, Typeflag: it.typeflag, Mode: it.mode, Linkname: it.linkname}
		if it.typeflag == tar.TypeReg {
			hd.Size = int64(len(it.body))
		}
		if err := tw.WriteHeader(hd); err != nil {
			t.Fatalf("write header: %v", err)
		}
		if it.typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(it.body)); err != nil {
				t.Fatalf("write body: %v", err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gz: %v", err)
	}
	return buf.Bytes()
}

func sha256hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// goSDK builds a minimal but valid SDK archive containing go/bin/go.
func goSDK(t *testing.T) []byte {
	return makeTarGz(t, []tarItem{
		{name: "go/", typeflag: tar.TypeDir, mode: 0o755},
		{name: "go/bin/", typeflag: tar.TypeDir, mode: 0o755},
		{name: "go/bin/go", typeflag: tar.TypeReg, mode: 0o755, body: "#!/bin/sh\n"},
		{name: "go/bin/gofmt", typeflag: tar.TypeSymlink, linkname: "go"},
	})
}

// errRoundTripper makes every HTTP request fail at the transport level.
type errRoundTripper struct{}

func (errRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("transport boom")
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read boom") }

// bodyRoundTripper returns a 200 response with a caller-supplied body, used
// to exercise body-read error paths without a real server.
type bodyRoundTripper struct{ body io.ReadCloser }

func (b bodyRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       b.body,
		Header:     make(http.Header),
	}, nil
}

// --- accessor defaults ---------------------------------------------------

func TestAccessorDefaults(t *testing.T) {
	m := &Manager{}
	if m.baseURL() != DefaultBaseURL {
		t.Errorf("baseURL default = %q", m.baseURL())
	}
	if m.client() != http.DefaultClient {
		t.Error("client default not http.DefaultClient")
	}
	if m.goos() == "" || m.goarch() == "" {
		t.Error("goos/goarch should fall back to runtime")
	}
	m.logf("no panic %d", 1) // Logf nil branch

	m2 := &Manager{BaseURL: "http://x/", HTTPClient: &http.Client{}, GOOS: "plan9", GOARCH: "mips"}
	if m2.baseURL() != "http://x/" || m2.goos() != "plan9" || m2.goarch() != "mips" {
		t.Error("explicit accessors not honoured")
	}
	if m2.client() == http.DefaultClient {
		t.Error("explicit client not honoured")
	}
}

func TestNormalizeVersion(t *testing.T) {
	cases := map[string]string{"": "", "1.26.4": "go1.26.4", "go1.26.4": "go1.26.4"}
	for in, want := range cases {
		if got := NormalizeVersion(in); got != want {
			t.Errorf("NormalizeVersion(%q) = %q want %q", in, got, want)
		}
	}
}

func TestExeSuffixAndGoBinPath(t *testing.T) {
	if exeSuffix("windows") != ".exe" || exeSuffix("linux") != "" {
		t.Error("exeSuffix wrong")
	}
	m := &Manager{CacheDir: "/c", GOOS: "windows", GOARCH: "amd64"}
	want := filepath.Join("/c", "go1.26.4", "go", "bin", "go.exe")
	if got := m.GoBinPath("go1.26.4"); got != want {
		t.Errorf("GoBinPath = %q want %q", got, want)
	}
}

func TestArchiveName(t *testing.T) {
	m := &Manager{GOOS: "linux", GOARCH: "arm64"}
	if got := m.archiveName("go1.26.4"); got != "go1.26.4.linux-arm64.tar.gz" {
		t.Errorf("archiveName = %q", got)
	}
}

// --- manifest / version --------------------------------------------------

func manifestServer(t *testing.T, stableBody, allBody string, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			w.WriteHeader(status)
		}
		if r.URL.Query().Get("include") == "all" {
			io.WriteString(w, allBody)
		} else {
			io.WriteString(w, stableBody)
		}
	}))
}

func TestFetchManifestErrors(t *testing.T) {
	m := &Manager{HTTPClient: &http.Client{Transport: errRoundTripper{}}}
	if _, err := m.fetchManifest(false); err == nil {
		t.Error("want transport error")
	}

	srv := manifestServer(t, "", "", http.StatusInternalServerError)
	defer srv.Close()
	m2 := &Manager{BaseURL: srv.URL + "/"}
	if _, err := m2.fetchManifest(true); err == nil {
		t.Error("want HTTP-status error")
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "{not json")
	}))
	defer bad.Close()
	m3 := &Manager{BaseURL: bad.URL + "/"}
	if _, err := m3.fetchManifest(false); err == nil {
		t.Error("want decode error")
	}
}

func TestLatestVersion(t *testing.T) {
	body := `[{"version":"go1.26.4","stable":true,"files":[]},{"version":"go1.25.9","stable":true,"files":[]}]`
	srv := manifestServer(t, body, body, 0)
	defer srv.Close()
	m := &Manager{BaseURL: srv.URL + "/"}
	v, err := m.LatestVersion()
	if err != nil || v != "go1.26.4" {
		t.Fatalf("LatestVersion = %q, %v", v, err)
	}

	// no stable release
	srv2 := manifestServer(t, `[{"version":"go1.27rc1","stable":false,"files":[]}]`, "", 0)
	defer srv2.Close()
	m2 := &Manager{BaseURL: srv2.URL + "/"}
	if _, err := m2.LatestVersion(); err == nil {
		t.Error("want no-stable error")
	}

	// manifest fetch error
	m3 := &Manager{HTTPClient: &http.Client{Transport: errRoundTripper{}}}
	if _, err := m3.LatestVersion(); err == nil {
		t.Error("want fetch error")
	}
}

// --- resolveFile ---------------------------------------------------------

func TestResolveFile(t *testing.T) {
	arch := goSDK(t)
	sum := sha256hex(arch)
	stable := fmt.Sprintf(`[{"version":"go1.99.0","stable":true,"files":[]},
		{"version":"go1.26.4","stable":true,"files":[
		{"filename":"go1.26.4.linux-amd64.tar.gz","os":"linux","arch":"amd64","version":"go1.26.4","sha256":%q,"kind":"archive"}]}]`, sum)

	srv := manifestServer(t, stable, stable, 0)
	defer srv.Close()
	m := &Manager{BaseURL: srv.URL + "/", GOOS: "linux", GOARCH: "amd64"}
	f, err := m.resolveFile("go1.26.4")
	if err != nil || f.SHA256 != sum {
		t.Fatalf("resolveFile stable = %+v, %v", f, err)
	}

	// found only in the include=all manifest (fallback path)
	srv2 := manifestServer(t, `[]`, stable, 0)
	defer srv2.Close()
	m2 := &Manager{BaseURL: srv2.URL + "/", GOOS: "linux", GOARCH: "amd64"}
	if _, err := m2.resolveFile("go1.26.4"); err != nil {
		t.Fatalf("resolveFile fallback: %v", err)
	}

	// not found anywhere
	srv3 := manifestServer(t, `[]`, `[]`, 0)
	defer srv3.Close()
	m3 := &Manager{BaseURL: srv3.URL + "/", GOOS: "linux", GOARCH: "amd64"}
	if _, err := m3.resolveFile("go1.26.4"); err == nil {
		t.Error("want not-found error")
	}

	// first fetch errors
	m4 := &Manager{HTTPClient: &http.Client{Transport: errRoundTripper{}}}
	if _, err := m4.resolveFile("go1.26.4"); err == nil {
		t.Error("want first-fetch error")
	}

	// second (include=all) fetch errors: stable ok+empty, all -> 500
	srv5 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("include") == "all" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, "[]")
	}))
	defer srv5.Close()
	m5 := &Manager{BaseURL: srv5.URL + "/", GOOS: "linux", GOARCH: "amd64"}
	if _, err := m5.resolveFile("go1.26.4"); err == nil {
		t.Error("want second-fetch error")
	}
}

// --- Ensure (full happy path + error branches) ---------------------------

func ensureServer(t *testing.T, version string, arch []byte, goos, goarch string) *httptest.Server {
	t.Helper()
	name := version + "." + goos + "-" + goarch + ".tar.gz"
	sum := sha256hex(arch)
	manifest := fmt.Sprintf(`[{"version":%q,"stable":true,"files":[
		{"filename":%q,"os":%q,"arch":%q,"version":%q,"sha256":%q,"kind":"archive"}]}]`,
		version, name, goos, goarch, version, sum)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, name) {
			w.Write(arch)
			return
		}
		io.WriteString(w, manifest)
	}))
}

func TestEnsureHappyPathAndCacheHit(t *testing.T) {
	arch := goSDK(t)
	srv := ensureServer(t, "go1.26.4", arch, "linux", "amd64")
	defer srv.Close()

	var logs []string
	dir := t.TempDir()
	m := &Manager{
		BaseURL: srv.URL + "/", CacheDir: dir, GOOS: "linux", GOARCH: "amd64",
		Logf: func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) },
	}
	// bare version normalises; download+verify+extract
	goBin, err := m.Ensure("1.26.4")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, err := os.Stat(goBin); err != nil {
		t.Fatalf("go bin missing: %v", err)
	}
	if !strings.HasSuffix(goBin, filepath.Join("go1.26.4", "go", "bin", "go")) {
		t.Errorf("unexpected goBin %q", goBin)
	}
	if len(logs) == 0 {
		t.Error("expected progress logs")
	}
	// verify symlink extracted
	if _, err := os.Lstat(filepath.Join(dir, "go1.26.4", "go", "bin", "gofmt")); err != nil {
		t.Errorf("symlink not extracted: %v", err)
	}

	// second call = cache hit, no server needed
	srv.Close()
	if _, err := m.Ensure("go1.26.4"); err != nil {
		t.Fatalf("cache-hit Ensure: %v", err)
	}
}

func TestEnsureResolveError(t *testing.T) {
	srv := manifestServer(t, `[]`, `[]`, 0)
	defer srv.Close()
	m := &Manager{BaseURL: srv.URL + "/", CacheDir: t.TempDir(), GOOS: "linux", GOARCH: "amd64"}
	if _, err := m.Ensure("go1.26.4"); err == nil {
		t.Error("want resolve error")
	}
}

func TestEnsureMkdirError(t *testing.T) {
	arch := goSDK(t)
	srv := ensureServer(t, "go1.26.4", arch, "linux", "amd64")
	defer srv.Close()
	// CacheDir is a regular file -> MkdirAll(sdkDir) fails.
	f := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := &Manager{BaseURL: srv.URL + "/", CacheDir: f, GOOS: "linux", GOARCH: "amd64"}
	if _, err := m.Ensure("go1.26.4"); err == nil {
		t.Error("want mkdir error")
	}
}

func TestEnsureChecksumMismatch(t *testing.T) {
	arch := goSDK(t)
	// Manifest advertises a wrong checksum.
	name := "go1.26.4.linux-amd64.tar.gz"
	manifest := fmt.Sprintf(`[{"version":"go1.26.4","stable":true,"files":[
		{"filename":%q,"os":"linux","arch":"amd64","version":"go1.26.4","sha256":"deadbeef","kind":"archive"}]}]`, name)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, name) {
			w.Write(arch)
			return
		}
		io.WriteString(w, manifest)
	}))
	defer srv.Close()
	dir := t.TempDir()
	m := &Manager{BaseURL: srv.URL + "/", CacheDir: dir, GOOS: "linux", GOARCH: "amd64"}
	if _, err := m.Ensure("go1.26.4"); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("want checksum error, got %v", err)
	}
	// failed install dir must be cleaned up
	if _, err := os.Stat(filepath.Join(dir, "go1.26.4")); !os.IsNotExist(err) {
		t.Error("sdk dir should be removed on failure")
	}
}

func TestEnsureBinMissingAfterExtract(t *testing.T) {
	// Valid archive + checksum, but no go/bin/go inside.
	arch := makeTarGz(t, []tarItem{{name: "go/", typeflag: tar.TypeDir, mode: 0o755}})
	srv := ensureServer(t, "go1.26.4", arch, "linux", "amd64")
	defer srv.Close()
	m := &Manager{BaseURL: srv.URL + "/", CacheDir: t.TempDir(), GOOS: "linux", GOARCH: "amd64"}
	if _, err := m.Ensure("go1.26.4"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("want missing-bin error, got %v", err)
	}
}

// --- downloadVerifyExtract direct error branches -------------------------

func TestDownloadVerifyExtractErrors(t *testing.T) {
	entry := FileEntry{Filename: "go1.26.4.linux-amd64.tar.gz", SHA256: "x"}

	// transport error
	m := &Manager{HTTPClient: &http.Client{Transport: errRoundTripper{}}}
	if err := m.downloadVerifyExtract(entry, t.TempDir()); err == nil {
		t.Error("want download error")
	}

	// non-200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	m2 := &Manager{BaseURL: srv.URL + "/"}
	if err := m2.downloadVerifyExtract(entry, t.TempDir()); err == nil {
		t.Error("want HTTP error")
	}

	// body read error: transport returns 200 with a failing body
	m3 := &Manager{HTTPClient: &http.Client{Transport: bodyRoundTripper{io.NopCloser(errReader{})}}}
	if err := m3.downloadVerifyExtract(entry, t.TempDir()); err == nil {
		t.Error("want body-read error")
	}

	// checksum mismatch
	srv4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "whatever")
	}))
	defer srv4.Close()
	m4 := &Manager{BaseURL: srv4.URL + "/"}
	if err := m4.downloadVerifyExtract(entry, t.TempDir()); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("want checksum error, got %v", err)
	}

	// extract error: checksum matches but body is not a gzip stream
	body := "not gzip"
	srv5 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, body)
	}))
	defer srv5.Close()
	m5 := &Manager{BaseURL: srv5.URL + "/"}
	entry5 := FileEntry{Filename: "go1.26.4.linux-amd64.tar.gz", SHA256: sha256hex([]byte(body))}
	if err := m5.downloadVerifyExtract(entry5, t.TempDir()); err == nil || !strings.Contains(err.Error(), "extract") {
		t.Errorf("want extract error, got %v", err)
	}
}

// --- extractTarGz branch coverage ----------------------------------------

func TestExtractTarGzGzipError(t *testing.T) {
	if err := extractTarGz(strings.NewReader("not gzip"), t.TempDir()); err == nil {
		t.Error("want gzip error")
	}
}

func TestExtractTarGzUnsafePath(t *testing.T) {
	arch := makeTarGz(t, []tarItem{{name: "../escape", typeflag: tar.TypeReg, mode: 0o644, body: "x"}})
	if err := extractTarGz(bytes.NewReader(arch), t.TempDir()); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("want unsafe-path error, got %v", err)
	}
}

func TestExtractTarGzTarError(t *testing.T) {
	// Valid gzip wrapping bytes that are not a valid tar.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Write([]byte("this is definitely not a tar archive at all, nope"))
	gz.Close()
	if err := extractTarGz(bytes.NewReader(buf.Bytes()), t.TempDir()); err == nil {
		t.Error("want tar error")
	}
}

func TestExtractTarGzDirError(t *testing.T) {
	dest := t.TempDir()
	// Pre-create dest/go as a file so MkdirAll(dest/go) fails for a dir entry.
	if err := os.WriteFile(filepath.Join(dest, "go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	arch := makeTarGz(t, []tarItem{{name: "go/", typeflag: tar.TypeDir, mode: 0o755}})
	if err := extractTarGz(bytes.NewReader(arch), dest); err == nil {
		t.Error("want dir mkdir error")
	}
}

func TestExtractTarGzRegMkdirError(t *testing.T) {
	dest := t.TempDir()
	// dest/go is a file; a reg entry go/x needs MkdirAll(dest/go) -> fails.
	if err := os.WriteFile(filepath.Join(dest, "go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	arch := makeTarGz(t, []tarItem{{name: "go/x", typeflag: tar.TypeReg, mode: 0o644, body: "y"}})
	if err := extractTarGz(bytes.NewReader(arch), dest); err == nil {
		t.Error("want reg mkdir error")
	}
}

func TestExtractTarGzRegWriteError(t *testing.T) {
	dest := t.TempDir()
	// Pre-create dest/go/x as a directory so OpenFile(dest/go/x) fails.
	if err := os.MkdirAll(filepath.Join(dest, "go", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	arch := makeTarGz(t, []tarItem{{name: "go/x", typeflag: tar.TypeReg, mode: 0o644, body: "y"}})
	if err := extractTarGz(bytes.NewReader(arch), dest); err == nil {
		t.Error("want reg write error")
	}
}

func TestExtractTarGzSymlinkError(t *testing.T) {
	dest := t.TempDir()
	// Symlink into a non-existent parent dir -> os.Symlink fails.
	arch := makeTarGz(t, []tarItem{{name: "go/missing/link", typeflag: tar.TypeSymlink, linkname: "go"}})
	if err := extractTarGz(bytes.NewReader(arch), dest); err == nil {
		t.Error("want symlink error")
	}
}

// --- writeFile direct branches -------------------------------------------

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "f")
	if err := writeFile(target, strings.NewReader("hello"), 0o644); err != nil {
		t.Fatalf("writeFile: %v", err)
	}
	b, _ := os.ReadFile(target)
	if string(b) != "hello" {
		t.Errorf("content = %q", b)
	}

	// open error: parent does not exist
	if err := writeFile(filepath.Join(dir, "nope", "f"), strings.NewReader("x"), 0o644); err == nil {
		t.Error("want open error")
	}

	// copy error: reader fails mid-stream
	if err := writeFile(filepath.Join(dir, "g"), errReader{}, 0o644); err == nil {
		t.Error("want copy error")
	}
}
