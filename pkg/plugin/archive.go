package plugin

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Archive limits and extraction rules are authoritative here. The plugin
// guide references these constants instead of copying their values.
const (
	// MaxUploadBytes is the maximum compressed archive core accepts.
	MaxUploadBytes    = 256 << 20
	maxExtractedBytes = 512 << 20
	maxArchiveFiles   = 10000
)

// ExtractArchive unpacks a tar or tar.gz stream into dst. The manifest must be
// at the archive root. Symlinks, hardlinks, devices, absolute paths, parent
// traversal and oversized archives are rejected.
func ExtractArchive(dst string, r io.Reader) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}

	br := bufio.NewReaderSize(r, 32<<10)
	var src io.Reader = br
	magic, _ := br.Peek(2)
	if len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return fmt.Errorf("invalid gzip stream: %w", err)
		}
		defer gz.Close()
		src = gz
	}

	tr := tar.NewReader(src)
	var files int
	var extracted int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("invalid tar stream: %w", err)
		}

		files++
		if files > maxArchiveFiles {
			return fmt.Errorf("archive contains more than %d entries", maxArchiveFiles)
		}

		name, err := archiveName(hdr.Name)
		if err != nil {
			return err
		}
		if name == "" {
			continue
		}

		target, err := safeJoin(dst, name)
		if err != nil {
			return fmt.Errorf("invalid archive path %q: %w", hdr.Name, err)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || extracted+hdr.Size > maxExtractedBytes {
				return fmt.Errorf("archive expands beyond %d bytes", maxExtractedBytes)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode).Perm()
			if mode == 0 {
				mode = 0o644
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			n, copyErr := io.Copy(f, io.LimitReader(tr, hdr.Size))
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			if n != hdr.Size {
				return fmt.Errorf("short read while extracting %q", hdr.Name)
			}
			extracted += n
		default:
			return fmt.Errorf("unsupported archive entry type for %q", hdr.Name)
		}
	}
	return nil
}

func archiveName(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimPrefix(name, "./")
	name = path.Clean(name)
	if name == "." {
		return "", nil
	}
	if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
		return "", fmt.Errorf("archive path %q escapes the plugin directory", name)
	}
	if strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("archive path %q contains a NUL byte", name)
	}
	return name, nil
}

type maxReader struct {
	r   io.Reader
	n   int64
	max int64
}

func (m *maxReader) Read(p []byte) (int, error) {
	if m.n >= m.max {
		return 0, fmt.Errorf("upload exceeds %d bytes", m.max)
	}
	if int64(len(p)) > m.max-m.n {
		p = p[:m.max-m.n]
	}
	n, err := m.r.Read(p)
	m.n += int64(n)
	return n, err
}
