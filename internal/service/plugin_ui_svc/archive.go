package plugin_ui_svc

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
)

// tarOverheadPerEntry 是每个条目允许的头部、填充与扩展头体积。
const tarOverheadPerEntry = 8 << 10

var errBadArchive = errors.New("bad archive")

// countingReader 边读边计：余额用完返回 ErrTooLarge，ctx 结束返回它的原因。
type countingReader struct {
	ctx    context.Context
	r      io.Reader
	remain int64
	// err 是第一次读失败的原因，用来区分「读不到」与「写不进」。
	err error
}

func (c *countingReader) Read(b []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	if c.err = context.Cause(c.ctx); c.err != nil {
		return 0, c.err
	}
	n, err := c.r.Read(b)
	c.remain -= int64(n)
	if c.remain < 0 {
		c.err = safefetch.ErrTooLarge
		return 0, c.err
	}
	if err != nil && !errors.Is(err, io.EOF) {
		c.err = err
	}
	return n, err
}

func extractTarGz(ctx context.Context, r io.Reader, dst string, lim limits) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return errBadArchive
	}
	return extractTar(ctx, gz, dst, lim)
}

// extractTar 把 tar 流解到 dst，边写边核对总大小与条目数。写入经 os.Root，条目名与先前
// 解出的链接都带不出 dst；链接本身指向哪里由清单解析核对。
func extractTar(ctx context.Context, r io.Reader, dst string, lim limits) error {
	root, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	stream := &countingReader{ctx: ctx, r: r, remain: lim.extracted + int64(lim.entries)*tarOverheadPerEntry}
	tr := tar.NewReader(stream)
	x := &extraction{root: root, dirs: map[string]struct{}{".": {}}, remain: lim.extracted, entries: lim.entries}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err == nil {
			err = x.add(hdr, tr)
		} else if stream.err == nil {
			err = errBadArchive
		}
		if stream.err != nil {
			if errors.Is(stream.err, safefetch.ErrTooLarge) || ctx.Err() != nil {
				return stream.err
			}
			return errBadArchive
		}
		if err != nil {
			return err
		}
	}
}

type extraction struct {
	root    *os.Root
	dirs    map[string]struct{}
	remain  int64
	entries int
}

func (x *extraction) add(hdr *tar.Header, body io.Reader) error {
	if hdr.Typeflag == tar.TypeXGlobalHeader {
		return x.count()
	}
	unsafe := manifestProblem(strings.ToValidUTF8(hdr.Name, "?"), "", "unsafe archive entry")
	name := path.Clean(strings.ReplaceAll(hdr.Name, `\`, "/"))
	if !filepath.IsLocal(name) {
		return unsafe
	}
	if hdr.Typeflag == tar.TypeDir {
		return x.mkdirAll(name, unsafe)
	}
	if err := x.count(); err != nil {
		return err
	}
	if err := x.mkdirAll(path.Dir(name), unsafe); err != nil {
		return err
	}
	switch hdr.Typeflag {
	case tar.TypeReg:
		if hdr.Size > x.remain {
			return safefetch.ErrTooLarge
		}
		x.remain -= hdr.Size
		file, err := x.root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return unsafe
		}
		if _, err := io.Copy(file, body); err != nil {
			_ = file.Close()
			return err
		}
		return file.Close()
	case tar.TypeSymlink:
		if x.root.Symlink(hdr.Linkname, name) != nil {
			return unsafe
		}
		return nil
	default:
		return unsafe
	}
}

// count 记一个条目；目录也算，否则很深的路径能造出远多于条目数的目录。
func (x *extraction) count() error {
	if x.entries--; x.entries < 0 {
		return safefetch.ErrTooLarge
	}
	return nil
}

func (x *extraction) mkdirAll(dir string, unsafe error) error {
	if _, ok := x.dirs[dir]; ok {
		return nil
	}
	if err := x.mkdirAll(path.Dir(dir), unsafe); err != nil {
		return err
	}
	if err := x.count(); err != nil {
		return err
	}
	if x.root.Mkdir(dir, 0o700) != nil {
		return unsafe
	}
	x.dirs[dir] = struct{}{}
	return nil
}

// unwrapSingleDir 兼容打包时外面多套了一层目录的归档。
func unwrapSingleDir(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, pluginManifest)); err == nil {
		return dir
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		return dir
	}
	return filepath.Join(dir, entries[0].Name())
}
