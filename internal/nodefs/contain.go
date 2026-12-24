package nodefs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"continuum/internal/disk"
)

// Everything below a disk's data root can be edited by other people (Finder, the SMB access point), so a
// folder there may turn out to be a symbolic link to somewhere else. Local therefore opens file contents and
// changes files through os.Root, which refuses to leave the data root. Paths outside any data root (a COPY
// source on the Controller host) use the plain os calls.

// ErrOutside marks a path that is not inside a data root it may use.
var ErrOutside = errors.New("path is outside the data root")

// SplitRoot splits p at its data root. The outermost data root with a disk marker wins: folders below it are
// user content and may be named like a data root too. ok is false when p is not inside a data root.
func SplitRoot(p string) (root, rel string, ok bool) {
	p = filepath.Clean(p)
	marked := false
	for d := p; ; d = filepath.Dir(d) {
		if filepath.Base(d) == disk.DataRootName {
			_, err := os.Lstat(filepath.Join(d, disk.MarkerName))
			if err == nil || !marked {
				root, marked = d, marked || err == nil
			}
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if root == "" {
		return "", "", false
	}
	rel, err := filepath.Rel(root, p)
	return root, rel, err == nil
}

// CheckRoot refuses a data root that is itself a symbolic link.
func CheckRoot(root string) error {
	if fi, err := os.Lstat(root); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link: %w", root, ErrOutside)
	}
	return nil
}

// ops are the calls os.Root and package os have in common.
type ops interface {
	OpenFile(name string, flag int, perm fs.FileMode) (*os.File, error)
	MkdirAll(name string, perm fs.FileMode) error
	Remove(name string) error
	RemoveAll(name string) error
	Rename(from, to string) error
	Symlink(target, link string) error
	Chmod(name string, mode fs.FileMode) error
	Chtimes(name string, atime, mtime time.Time) error
}

type plainOS struct{}

func (plainOS) OpenFile(n string, flag int, perm fs.FileMode) (*os.File, error) {
	return os.OpenFile(n, flag, perm)
}
func (plainOS) MkdirAll(n string, perm fs.FileMode) error { return os.MkdirAll(n, perm) }
func (plainOS) Remove(n string) error                     { return os.Remove(n) }
func (plainOS) RemoveAll(n string) error                  { return os.RemoveAll(n) }
func (plainOS) Rename(from, to string) error              { return os.Rename(from, to) }
func (plainOS) Symlink(target, link string) error         { return os.Symlink(target, link) }
func (plainOS) Chmod(n string, mode fs.FileMode) error    { return os.Chmod(n, mode) }
func (plainOS) Chtimes(n string, a, m time.Time) error    { return os.Chtimes(n, a, m) }

// within runs f on p, confined to p's data root.
func within(p string, f func(o ops, name string) error) error {
	root, rel, ok := SplitRoot(p)
	if !ok || rel == "." { // the data root itself
		return f(plainOS{}, p)
	}
	if err := CheckRoot(root); err != nil {
		return err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	return f(r, rel)
}

// OpenFile is os.OpenFile confined to the data root.
func OpenFile(p string, flag int, perm fs.FileMode) (f *os.File, err error) {
	err = within(p, func(o ops, n string) error {
		f, err = o.OpenFile(n, flag, perm)
		return err
	})
	return f, err
}

// MkdirAll is os.MkdirAll confined to the data root (which is created when missing).
func MkdirAll(p string) error {
	if root, rel, ok := SplitRoot(p); ok && rel != "." {
		if err := CheckRoot(root); err != nil {
			return err
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return err
		}
	}
	return within(p, func(o ops, n string) error { return o.MkdirAll(n, 0o755) })
}

// Remove is os.Remove confined to the data root.
func Remove(p string) error { return within(p, func(o ops, n string) error { return o.Remove(n) }) }

// Rename is os.Rename confined to the data root; from and to must share it.
func Rename(from, to string) error {
	fr, _, _ := SplitRoot(from)
	tr, trel, _ := SplitRoot(to)
	if fr != tr {
		return fmt.Errorf("rename %s to %s: %w", from, to, ErrOutside)
	}
	return within(from, func(o ops, n string) error {
		if fr != "" {
			to = trel
		}
		return o.Rename(n, to)
	})
}

// SetMeta applies mode and mtime (0 = keep); what the filesystem does not support is ignored.
func SetMeta(p string, mode fs.FileMode, mtimeNs int64) {
	_ = within(p, func(o ops, n string) error {
		_ = o.Chmod(n, mode.Perm())
		if mtimeNs != 0 {
			_ = o.Chtimes(n, time.Now(), time.Unix(0, mtimeNs))
		}
		return nil
	})
}

// Resolve returns p with the symbolic links of its existing part resolved.
func Resolve(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	rest := ""
	for d := p; ; d = filepath.Dir(d) {
		real, err := filepath.EvalSymlinks(d)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if _, lerr := os.Lstat(d); !errors.Is(lerr, fs.ErrNotExist) || filepath.Dir(d) == d {
			return "", err // unreadable, or a dangling link
		}
		rest = filepath.Join(filepath.Base(d), rest)
	}
}

// Under reports whether p, with links resolved, is dir or lies inside it. Ancestors are compared by identity,
// not by name, so another spelling on a case-insensitive filesystem gives the same answer.
func Under(p, dir string) bool {
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	rp, err := Resolve(p)
	if err != nil {
		return false
	}
	for d := rp; ; d = filepath.Dir(d) {
		if fi, err := os.Stat(d); err == nil && os.SameFile(fi, want) {
			return true
		}
		if filepath.Dir(d) == d {
			return false
		}
	}
}
