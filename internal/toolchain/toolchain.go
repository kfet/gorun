// Package toolchain resolves, downloads, verifies and caches Go SDK
// toolchains from the official go.dev distribution, so a host without
// Go can still run `go` subcommands on demand.
//
// All external dependencies (HTTP endpoint, cache directory, log sink)
// are injected through Manager fields, making the package fully testable
// without touching the network or a real Go installation.
package toolchain

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DefaultBaseURL is the official Go download endpoint. It serves both the
// release manifest (?mode=json) and the per-platform archives.
const DefaultBaseURL = "https://go.dev/dl/"

// FileEntry is one downloadable file within a Release, mirroring the JSON
// served by go.dev/dl/?mode=json.
type FileEntry struct {
	Filename string `json:"filename"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Version  string `json:"version"`
	SHA256   string `json:"sha256"`
	Kind     string `json:"kind"`
}

// Release is one Go release entry from the manifest.
type Release struct {
	Version string      `json:"version"`
	Stable  bool        `json:"stable"`
	Files   []FileEntry `json:"files"`
}

// Manager downloads and caches Go toolchains. The zero value is not
// usable; construct one and set at least CacheDir.
type Manager struct {
	// BaseURL is the Go download endpoint; defaults to DefaultBaseURL.
	BaseURL string
	// CacheDir is where extracted SDKs live, one subdir per version.
	CacheDir string
	// HTTPClient is used for all requests; defaults to http.DefaultClient.
	HTTPClient *http.Client
	// Logf, if non-nil, receives human-readable progress messages.
	Logf func(format string, args ...any)
	// GOOS / GOARCH override the target platform; default to runtime values.
	GOOS   string
	GOARCH string
}

func (m *Manager) baseURL() string {
	if m.BaseURL != "" {
		return m.BaseURL
	}
	return DefaultBaseURL
}

func (m *Manager) client() *http.Client {
	if m.HTTPClient != nil {
		return m.HTTPClient
	}
	return http.DefaultClient
}

func (m *Manager) goos() string {
	if m.GOOS != "" {
		return m.GOOS
	}
	return runtime.GOOS
}

func (m *Manager) goarch() string {
	if m.GOARCH != "" {
		return m.GOARCH
	}
	return runtime.GOARCH
}

func (m *Manager) logf(format string, args ...any) {
	if m.Logf != nil {
		m.Logf(format, args...)
	}
}

// fetchManifest retrieves and decodes the release manifest. When all is
// true, archived (non-current) releases are included.
func (m *Manager) fetchManifest(all bool) ([]Release, error) {
	url := m.baseURL() + "?mode=json"
	if all {
		url += "&include=all"
	}
	resp, err := m.client().Get(url)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch manifest: HTTP %d", resp.StatusCode)
	}
	var rels []Release
	if err := json.NewDecoder(resp.Body).Decode(&rels); err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	return rels, nil
}

// LatestVersion returns the newest stable release version (e.g. "go1.26.4").
func (m *Manager) LatestVersion() (string, error) {
	rels, err := m.fetchManifest(false)
	if err != nil {
		return "", err
	}
	for _, r := range rels {
		if r.Stable {
			return r.Version, nil
		}
	}
	return "", fmt.Errorf("no stable release found in manifest")
}

// NormalizeVersion ensures a "go" prefix (e.g. "1.26.4" -> "go1.26.4").
func NormalizeVersion(v string) string {
	if v == "" {
		return v
	}
	if strings.HasPrefix(v, "go") {
		return v
	}
	return "go" + v
}

// archiveName is the expected archive filename for a version on this target.
func (m *Manager) archiveName(version string) string {
	return version + "." + m.goos() + "-" + m.goarch() + ".tar.gz"
}

// resolveFile finds the archive FileEntry for version on this target,
// consulting the stable manifest first then the full (include=all) one.
func (m *Manager) resolveFile(version string) (FileEntry, error) {
	want := m.archiveName(version)
	for _, all := range []bool{false, true} {
		rels, err := m.fetchManifest(all)
		if err != nil {
			return FileEntry{}, err
		}
		for _, r := range rels {
			if r.Version != version {
				continue
			}
			for _, f := range r.Files {
				if f.Filename == want {
					return f, nil
				}
			}
		}
	}
	return FileEntry{}, fmt.Errorf("no archive %q found in manifest", want)
}

// GoBinPath is the path to the `go` binary for version inside the cache.
func (m *Manager) GoBinPath(version string) string {
	return filepath.Join(m.CacheDir, version, "go", "bin", "go"+exeSuffix(m.goos()))
}

func exeSuffix(goos string) string {
	if goos == "windows" {
		return ".exe"
	}
	return ""
}

// Ensure makes sure the toolchain for version is installed and returns the
// path to its `go` binary, downloading + verifying + extracting on a cache
// miss. version may be bare ("1.26.4") or prefixed ("go1.26.4").
func (m *Manager) Ensure(version string) (string, error) {
	version = NormalizeVersion(version)
	goBin := m.GoBinPath(version)
	if _, err := os.Stat(goBin); err == nil {
		return goBin, nil // cache hit
	}

	entry, err := m.resolveFile(version)
	if err != nil {
		return "", err
	}

	sdkDir := filepath.Join(m.CacheDir, version)
	if err := os.MkdirAll(sdkDir, 0o755); err != nil {
		return "", fmt.Errorf("create cache dir: %w", err)
	}

	m.logf("downloading %s (%s)", entry.Filename, version)
	if err := m.downloadVerifyExtract(entry, sdkDir); err != nil {
		// Leave no half-extracted tree behind on failure.
		os.RemoveAll(sdkDir)
		return "", err
	}
	if _, err := os.Stat(goBin); err != nil {
		os.RemoveAll(sdkDir)
		return "", fmt.Errorf("toolchain extracted but %s missing", goBin)
	}
	return goBin, nil
}

// downloadVerifyExtract downloads the archive into memory, verifies its
// SHA256 against the manifest entry, and only then extracts it — so an
// archive with a bad digest is never written to disk. A Go SDK is tens of
// MB; buffering it is fine for a one-time toolchain fetch.
func (m *Manager) downloadVerifyExtract(entry FileEntry, sdkDir string) error {
	resp, err := m.client().Get(m.baseURL() + entry.Filename)
	if err != nil {
		return fmt.Errorf("download %s: %w", entry.Filename, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", entry.Filename, resp.StatusCode)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("download body: %w", err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != entry.SHA256 {
		return fmt.Errorf("checksum mismatch for %s: got %s want %s", entry.Filename, got, entry.SHA256)
	}

	m.logf("verified checksum, extracting %s", entry.Filename)
	if err := extractTarGz(bytes.NewReader(data), sdkDir); err != nil {
		return fmt.Errorf("extract: %w", err)
	}
	return nil
}

// extractTarGz extracts a gzipped tar stream into dest. Archive entries are
// expected to be prefixed with "go/"; path traversal is rejected.
func extractTarGz(r io.Reader, dest string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(dest)
	for {
		hd, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target := filepath.Join(dest, hd.Name)
		if target != cleanDest && !strings.HasPrefix(target, cleanDest+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe path in archive: %q", hd.Name)
		}
		switch hd.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := writeFile(target, tr, os.FileMode(hd.Mode)); err != nil {
				return err
			}
		case tar.TypeSymlink:
			os.Remove(target)
			if err := os.Symlink(hd.Linkname, target); err != nil {
				return err
			}
		}
	}
}

func writeFile(target string, r io.Reader, mode os.FileMode) error {
	f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
