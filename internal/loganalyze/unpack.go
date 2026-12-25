package loganalyze

import (
	"archive/tar"
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrTooLarge is returned for an archive that holds more than is unpacked. A few
// kilobytes can unpack to terabytes.
var ErrTooLarge = errors.New("the archive is too large to unpack")

// limits bounds what one archive may cost.
type limits struct {
	written int64 // bytes put on disk: logs only, see member
	read    int64 // bytes decompressed, with what is passed over
	files   int
}

var unpackLimits = limits{written: 4 << 30, read: 16 << 30, files: 200_000}

type unpacker struct {
	dst  string
	left limits
	max  limits
}

func newUnpacker(dst string) *unpacker {
	return &unpacker{dst: dst, left: unpackLimits, max: unpackLimits}
}

func size(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%d GiB", n>>30)
	}
	return fmt.Sprintf("%d bytes", n)
}

// counted reads r against the limit on decompressed bytes.
type counted struct {
	r io.Reader
	u *unpacker
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.u.left.read -= int64(n)
	if c.u.left.read < 0 {
		return 0, fmt.Errorf("%w: it unpacks to more than %s", ErrTooLarge, size(c.u.max.read))
	}
	return n, err
}

func (u *unpacker) tar(src string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	r, err := decompressor(src, f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(counted{r, u})
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := u.member(hdr.Name, hdr.FileInfo().IsDir(), tr); err != nil {
			return err
		}
	}
}

func (u *unpacker) zip(src string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		err = u.member(zf.Name, zf.FileInfo().IsDir(), counted{rc, u})
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// single unpacks one compressed file.
func (u *unpacker) single(src string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	r, err := decompressor(src, f)
	if err != nil {
		return err
	}
	return u.member(strings.TrimSuffix(filepath.Base(src), filepath.Ext(src)), false, counted{r, u})
}

// member writes one archive member under dst, guarding against path traversal
// (zip-slip). A file that would not be analyzed, for its kind or its size, is only
// marked there, so that the report counts it as skipped.
func (u *unpacker) member(name string, isDir bool, r io.Reader) error {
	target := filepath.Join(u.dst, name)
	if !strings.HasPrefix(target, filepath.Clean(u.dst)+string(os.PathSeparator)) && target != filepath.Clean(u.dst) {
		return fmt.Errorf("unsafe path in archive: %s", name)
	}
	if u.left.files--; u.left.files < 0 {
		return fmt.Errorf("%w: it has more than %d files", ErrTooLarge, u.max.files)
	}
	if isDir {
		return os.MkdirAll(target, 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	if !looksTextual(target, 0) {
		return nil
	}
	most := min(int64(maxFileBytes), u.left.written)
	n, err := io.Copy(out, io.LimitReader(r, most+1))
	if err != nil {
		return err
	}
	if n > most {
		// Is it the logs that are too many, or this one file too large to be read?
		rest, err := io.Copy(io.Discard, io.LimitReader(r, maxFileBytes+1-n))
		if err != nil {
			return err
		}
		n += rest
	}
	if n > maxFileBytes {
		// Its size alone says to skip it; as a hole it takes no space.
		if err := out.Truncate(0); err != nil {
			return err
		}
		return out.Truncate(maxFileBytes + 1)
	}
	if n > most {
		return fmt.Errorf("%w: it holds more than %s of logs; take only the ones that matter", ErrTooLarge, size(u.max.written))
	}
	u.left.written -= n
	return nil
}
