package pkgmgr

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// maxDownload caps one HTTP download, so a runaway URL cannot exhaust memory.
const maxDownload = 256 << 20

// getURL fetches a URL over HTTPS/HTTP following ctx. With a non-empty
// cacheDir the response body is cached on disk under its URL hash, so a
// resolution pass and an install pass (or a reinstall) download once.
func getURL(ctx context.Context, client *http.Client, cacheDir, url string) ([]byte, error) {
	if cacheDir != "" {
		key := sha256.Sum256([]byte(url))
		path := filepath.Join(cacheDir, hex.EncodeToString(key[:])+".data")
		if data, err := os.ReadFile(path); err == nil {
			return data, nil
		}
		data, err := httpGet(ctx, client, url)
		if err != nil {
			return nil, err
		}
		// Write through a temp file and rename, so a concurrent reader (or a
		// crash) never sees torn cache bytes.
		if err := writeFileAtomic(path, data); err != nil {
			return data, nil // the download is still good; a read-only cache is fine
		}
		return data, nil
	}
	return httpGet(ctx, client, url)
}

// writeFileAtomic writes data to path via a sibling temp file and rename.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func httpGet(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("bad URL %q: %v", url, err)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot fetch %s: %v", url, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cannot fetch %s: HTTP %d", url, res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxDownload+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %v", url, err)
	}
	if len(data) > maxDownload {
		return nil, fmt.Errorf("%s is larger than the %d MiB download limit", url, maxDownload>>20)
	}
	return data, nil
}

// unpackArchive writes the archive's files into dir. Zip, tar and tar.gz are
// supported (the two shapes rock sources and GitHub archives come in), and a
// single leading directory is stripped, so the sources land directly in dir.
func unpackArchive(data []byte, dir string) error {
	switch {
	case len(data) >= 4 && bytes.Equal(data[:4], []byte("PK\x03\x04")):
		return unpackZip(data, dir)
	case len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b:
		return unpackTar(data, true, dir)
	case len(data) > 257 && string(data[257:262]) == "ustar":
		return unpackTar(data, false, dir)
	default:
		return fmt.Errorf("unsupported archive format (not zip, tar or tar.gz)")
	}
}

// contains reports whether child stays inside parent (zip-slip guard).
func contains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func unpackZip(data []byte, dir string) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("cannot unzip: %v", err)
	}
	// The archive is unpacked verbatim; a wrapping directory (GitHub
	// exports, name-version tarballs) is narrowed later by the tree pick,
	// which never mistakes a real layout directory like lua/ for a wrapper.
	sawFile := false
	for _, f := range reader.File {
		if strings.HasSuffix(f.Name, "/") {
			continue // explicit directory entries carry no content
		}
		name := f.Name
		if name == "" {
			continue
		}
		name = filepath.Clean(name)
		if !contains(dir, filepath.Join(dir, name)) {
			return fmt.Errorf("zip entry %q escapes the target directory", f.Name)
		}
		sawFile = true
		target := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("cannot unzip %q: %v", f.Name, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxDownload+1))
		rc.Close()
		if err != nil {
			return fmt.Errorf("cannot unzip %q: %v", f.Name, err)
		}
		if len(data) > maxDownload {
			return fmt.Errorf("zip entry %q exceeds the %d MiB limit", f.Name, maxDownload>>20)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	if !sawFile {
		return fmt.Errorf("the archive is empty")
	}
	return nil
}

func unpackTar(data []byte, gzipped bool, dir string) error {
	var reader io.Reader = bytes.NewReader(data)
	if gzipped {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("cannot gunzip: %v", err)
		}
		defer zr.Close()
		reader = zr
	}
	tr := tar.NewReader(reader)
	type entry struct {
		name string
		data []byte
	}
	var entries []entry
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("cannot untar: %v", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			continue // directories carry no content; symlinks are not honored
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxDownload))
		if err != nil {
			return fmt.Errorf("cannot untar %q: %v", hdr.Name, err)
		}
		entries = append(entries, entry{name: hdr.Name, data: data})
	}
	if len(entries) == 0 {
		return fmt.Errorf("the archive is empty")
	}
	// Unpacked verbatim; see unpackZip for why no leading directory is
	// stripped here.
	for _, e := range entries {
		name := e.name
		name = filepath.Clean(filepath.FromSlash(name))
		if name == "." || strings.HasPrefix(name, "..") {
			return fmt.Errorf("tar entry %q escapes the target directory", e.name)
		}
		target := filepath.Join(dir, name)
		if !contains(dir, target) {
			return fmt.Errorf("tar entry %q escapes the target directory", e.name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, e.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// gitClone clones url at ref (tag or branch; empty means the default branch)
// into dir and returns the checked-out commit. It shells out to the git
// binary: lug has zero Go dependencies, and git is the only way to speak the
// protocol without one.
func gitClone(ctx context.Context, url, ref, dir string) (string, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("git sources need the git binary, which is not installed")
	}
	// A hanging clone must not block forever when the host never set a
	// context (the HTTP client has its own timeout; git has none).
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	// URLs and refs become git arguments: anything starting with "-" would
	// be parsed as a flag instead of a value.
	for _, arg := range []string{url, ref} {
		if strings.HasPrefix(arg, "-") {
			return "", fmt.Errorf("bad git argument %q", arg)
		}
	}
	args := []string{"clone", "--depth", "1", "--quiet"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	args = append(args, url, dir)
	cmd := exec.CommandContext(ctx, git, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("git clone %s failed: %s", url, msg)
		}
		return "", fmt.Errorf("git clone %s failed: %v", url, err)
	}
	rev := exec.CommandContext(ctx, git, "-C", dir, "rev-parse", "HEAD")
	out, err := rev.Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse failed: %v", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// sha256Prefix hashes data for lockfile records.
func sha256Prefix(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256-" + hex.EncodeToString(sum[:])
}
