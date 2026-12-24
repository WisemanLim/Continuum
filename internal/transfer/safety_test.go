package transfer

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"continuum/internal/core"
)

func put(t *testing.T, p, body string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

func (v *env) scan() *ScanReport {
	v.t.Helper()
	rep, err := v.e.Scan(v.ctx, "research-pool", ScanOptions{})
	if err != nil {
		v.t.Fatal(err)
	}
	return rep
}

// `_` and `%` in a folder name are not wildcards: deleting it must leave similarly named folders alone.
func TestDeleteLeavesSimilarNames(t *testing.T) {
	v := newEnv(t)
	d := v.disk("d1", 100*MiB)
	v.volume(0, d)
	keep := []string{"data-2025/a", "dataX2025/b", "DATA_2025x/c", "50 off/d", "50 percent off/e"}
	for _, f := range append([]string{"data_2025/x", "50%off/y"}, keep...) {
		put(t, filepath.Join(d.DataRoot, f), f)
	}
	v.scan()
	for _, dir := range []string{"/data_2025", "/50%off"} {
		res, err := v.e.Delete(v.ctx, "research-pool", dir, true, true)
		if err != nil || res.Files != 1 {
			t.Fatalf("delete %s: %+v %v", dir, res, err)
		}
	}
	for _, f := range keep {
		if got := read(filepath.Join(d.DataRoot, f)); got != f {
			t.Errorf("%s was deleted too: %s", f, got)
		}
	}
}

// A folder on the disk that is really a link must not lead writes out of the data root.
func TestCopyStaysInDataRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	v := newEnv(t)
	d := v.disk("d1", 100*MiB)
	v.volume(0, d)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(d.DataRoot, "out")); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(v.root, "src")
	put(t, filepath.Join(src, "f.txt"), "x")
	j, err := v.e.Start(v.ctx, PlanRequest{Volume: "research-pool", Source: src, Destination: "/out"})
	if err != nil {
		t.Fatal(err)
	}
	if j = v.wait(j.ID); j.State != JobFailed {
		t.Errorf("job: %s %s", j.State, j.Error)
	}
	if ents, _ := os.ReadDir(outside); len(ents) > 0 {
		t.Fatalf("written outside the data root: %v", ents)
	}
}

// drainWhile starts draining d1 (one 8 MiB file) slowly and calls fn once the first half has been copied.
func drainWhile(t *testing.T, fn func(src string)) (*env, core.Disk, core.Disk, *Job) {
	v := newEnv(t)
	d1, d2 := v.disk("d1", 100*MiB), v.disk("d2", 100*MiB)
	v.volume(0, d1, d2)
	src := filepath.Join(d1.DataRoot, "big.bin")
	writeFile(t, src, 8*MiB)
	v.scan()
	j, err := v.e.Start(v.ctx, PlanRequest{Type: TypeDrain, Volume: "research-pool", Source: d1.ID, BwLimit: 16 * MiB})
	if err != nil {
		t.Fatal(err)
	}
	part := partialName(filepath.Join(d2.DataRoot, "big.bin"), j.ID)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if fi, err := os.Stat(part); err == nil && fi.Size() >= chunk {
			break
		}
		if time.Now().After(end) {
			t.Fatal("copy did not start")
		}
	}
	fn(src)
	return v, d1, d2, v.wait(j.ID)
}

// An edit made while a file is being moved must reach the target.
func TestMoveKeepsConcurrentEdit(t *testing.T) {
	_, _, d2, j := drainWhile(t, func(src string) {
		f, err := os.OpenFile(src, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString("EDITED") // in the part that is already copied
		f.Close()
	})
	b, _ := os.ReadFile(filepath.Join(d2.DataRoot, "big.bin"))
	if j.State != JobDone || int64(len(b)) != 8*MiB || !bytes.HasPrefix(b, []byte("EDITED")) {
		t.Fatalf("job %s %q: the edit was lost (%d bytes)", j.State, j.Error, len(b))
	}
}

// A file that never stops changing stays where it is and the job says so.
func TestMoveOfBusyFileKeepsSource(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	v, d1, d2, j := drainWhile(t, func(src string) {
		go func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				case <-time.After(time.Millisecond):
					os.Chtimes(src, time.Now(), time.Now().Add(time.Duration(i)*time.Second))
				}
			}
		}()
	})
	if j.State != JobFailed {
		t.Errorf("job: %s", j.State)
	}
	if _, err := os.Stat(filepath.Join(d1.DataRoot, "big.bin")); err != nil {
		t.Errorf("source: %v", err)
	}
	if n, _ := countFiles(t, d2.DataRoot); n != 0 {
		t.Errorf("%d file(s) left on the target", n)
	}
	if objs, _ := v.c.Locate(v.ctx, j.VolumeID, "/big.bin"); len(objs) != 1 || objs[0].DiskID != d1.ID {
		t.Errorf("catalog: %+v", objs)
	}
}

// A folder that cannot be read is unknown, not deleted.
func TestScanKeepsUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs POSIX permissions and a normal user")
	}
	v := newEnv(t)
	d := v.disk("d1", 100*MiB)
	vol := v.volume(0, d)
	put(t, filepath.Join(d.DataRoot, "locked/deep/a.txt"), "a")
	put(t, filepath.Join(d.DataRoot, "locked2/b.txt"), "b")
	v.scan()
	os.Remove(filepath.Join(d.DataRoot, "locked2/b.txt")) // really deleted: must still be noticed
	locked := filepath.Join(d.DataRoot, "locked")
	os.Chmod(locked, 0)
	defer os.Chmod(locked, 0o755)
	rep := v.scan()
	if len(rep.Removed) != 1 || rep.Removed[0].LogicalPath != "/locked2/b.txt" {
		t.Errorf("removed: %+v", rep.Removed)
	}
	for _, p := range []string{"/locked/deep/a.txt", "/locked/deep"} {
		if objs, err := v.c.Locate(v.ctx, vol.ID, p); err != nil || len(objs) != 1 {
			t.Errorf("%s left the catalog: %v", p, err)
		}
	}
}

// Draining is complete only when the disk is empty, not when the catalog is.
func TestDrainReportsUnregisteredFiles(t *testing.T) {
	v := newEnv(t)
	d1, d2 := v.disk("d1", 100*MiB), v.disk("d2", 100*MiB)
	vol := v.volume(0, d1, d2)
	put(t, filepath.Join(d1.DataRoot, "known.txt"), "k")
	v.scan()
	put(t, filepath.Join(d1.DataRoot, "dropped/in-finder.txt"), "f")
	put(t, filepath.Join(d1.DataRoot, ".DS_Store"), "meta")
	drain := func() *Job {
		j, err := v.e.Start(v.ctx, PlanRequest{Type: TypeDrain, Volume: vol.Slug, Source: d1.ID})
		if err != nil {
			t.Fatal(err)
		}
		return v.wait(j.ID)
	}
	if j := drain(); j.State != JobFailed || !strings.Contains(j.Error, "/dropped/in-finder.txt") {
		t.Errorf("drain: %s %q", j.State, j.Error)
	}
	if got, _ := v.c.GetDisk(v.ctx, d1.ID); got.State != core.StateOnline || got.VolumeID != vol.ID {
		t.Fatalf("disk left the volume with files on it: %s %q", got.State, got.VolumeID)
	}
	v.scan()
	if j := drain(); j.State != JobDone {
		t.Fatalf("drain after scan: %s %q", j.State, j.Error)
	}
	if got := read(filepath.Join(d2.DataRoot, "dropped/in-finder.txt")); got != "f" {
		t.Fatal(got)
	}
}

// Rename and restore must not replace a file the catalog does not know yet.
func TestRenameKeepsUnknownFile(t *testing.T) {
	v := newEnv(t)
	d := v.disk("d1", 100*MiB)
	v.volume(0, d)
	for _, f := range []string{"a.txt", "b.txt", "Case.txt"} {
		put(t, filepath.Join(d.DataRoot, f), f)
	}
	v.scan()
	put(t, filepath.Join(d.DataRoot, "new.txt"), "mine")
	if err := v.e.Rename(v.ctx, "research-pool", "/a.txt", "/new.txt"); core.CodeOf(err) != core.CodeConflict {
		t.Errorf("rename onto an existing file: %v", err)
	}
	if got := read(filepath.Join(d.DataRoot, "new.txt")); got != "mine" {
		t.Errorf("rename replaced new.txt: %s", got)
	}
	res, err := v.e.Delete(v.ctx, "research-pool", "/b.txt", false, false)
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(d.DataRoot, "b.txt"), "mine too")
	if _, err := v.e.Restore(v.ctx, res.Tombs[0]); core.CodeOf(err) != core.CodeConflict {
		t.Errorf("restore onto an existing file: %v", err)
	}
	if got := read(filepath.Join(d.DataRoot, "b.txt")); got != "mine too" {
		t.Errorf("restore replaced b.txt: %s", got)
	}
	if err := v.e.Rename(v.ctx, "research-pool", "/Case.txt", "/case.txt"); err != nil {
		t.Errorf("changing only the case: %v", err)
	}
}
