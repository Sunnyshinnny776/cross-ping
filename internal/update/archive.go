package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
)

const maxArchive = 64 << 20

func bounded(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, errors.New("release file exceeds size limit")
	}
	return b, nil
}

func assetName(v string) string {
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("cross-ping_%s_%s_%s%s", v, runtime.GOOS, runtime.GOARCH, ext)
}

func verify(manifest []byte, name string, data []byte) error {
	expected := fmt.Sprintf("%x", sha256.Sum256(data))
	matches := 0
	for _, line := range strings.Split(string(manifest), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return errors.New("invalid SHA256SUMS")
		}
		if fields[1] == name {
			matches++
			if !strings.EqualFold(fields[0], expected) {
				return errors.New("archive SHA-256 mismatch")
			}
		}
	}
	if matches != 1 {
		return errors.New("missing or duplicate archive checksum")
	}
	return nil
}

// Only the executable is read into memory. No archive path is used as an
// output filename. Unix archives also contain the crossping symlink.
func extract(data []byte, windows bool) ([]byte, error) {
	var program []byte
	bad := errors.New("unexpected release archive contents")
	if windows {
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range z.File {
			if !f.Mode().IsRegular() {
				return nil, bad
			}
			switch f.Name {
			case "crossping.cmd", "LICENSE", "THIRD_PARTY_NOTICES.txt":
				continue
			case "cross-ping.exe":
				if program != nil {
					return nil, bad
				}
				r, err := f.Open()
				if err != nil {
					return nil, err
				}
				program, err = bounded(r, maxArchive)
				r.Close()
				if err != nil {
					return nil, err
				}
			default:
				return nil, bad
			}
		}
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		limited := &io.LimitedReader{R: gz, N: maxArchive + (2 << 20)}
		tr := tar.NewReader(limited)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			switch h.Name {
			case "crossping":
				if h.Typeflag != tar.TypeSymlink || h.Linkname != "cross-ping" {
					return nil, bad
				}
			case "LICENSE", "THIRD_PARTY_NOTICES.txt":
				if h.Typeflag != tar.TypeReg {
					return nil, bad
				}
			case "cross-ping":
				if program != nil || h.Typeflag != tar.TypeReg || h.Mode&0111 == 0 {
					return nil, bad
				}
				program, err = bounded(tr, maxArchive)
				if err != nil {
					return nil, err
				}
			default:
				return nil, bad
			}
		}
		if _, err = io.Copy(io.Discard, limited); err != nil || limited.N == 0 {
			return nil, bad
		}
	}
	if len(program) == 0 {
		return nil, bad
	}
	return program, nil
}
