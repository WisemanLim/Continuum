package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"continuum/internal/agentproto"
)

// The agent changes files only inside a data root, inside the folders offered with --root, whatever links say.
func TestCommandsStayInsideRoots(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	base := t.TempDir()
	offered, other := filepath.Join(base, "offered"), filepath.Join(base, "other")
	data := filepath.Join(offered, ".continuum")
	os.MkdirAll(data, 0o755)
	os.MkdirAll(filepath.Join(other, ".continuum"), 0o755)
	secret := filepath.Join(other, "secret.txt")
	os.WriteFile(secret, []byte("s"), 0o600)
	os.Symlink(other, filepath.Join(data, "link"))
	os.Symlink(secret, filepath.Join(data, "alias"))
	os.Symlink(other, filepath.Join(offered, "disk2"))

	do := func(roots []string, op string, args any) error {
		b, _ := json.Marshal(args)
		_, err := New(&Config{Roots: roots}).do(context.Background(), agentproto.Command{Op: op, Args: b})
		return err
	}
	write := func(roots []string, p string) error {
		return do(roots, agentproto.OpWriteFile, agentproto.WriteFileArgs{Path: p, Data: []byte("x"), Mode: 0o644})
	}
	for _, roots := range [][]string{nil, {offered}} {
		if err := write(roots, filepath.Join(data, "sub/ok.txt")); err != nil {
			t.Errorf("roots %v: normal write: %v", roots, err)
		}
		for name, err := range map[string]error{
			"write through a link": write(roots, filepath.Join(data, "link/evil.txt")),
			"write to no disk":     write(roots, filepath.Join(offered, "evil.txt")),
			"read through a link":  do(roots, agentproto.OpReadFile, agentproto.PathArgs{Path: filepath.Join(data, "alias")}),
			"mkdir":                do(roots, agentproto.OpMkdirAll, agentproto.PathArgs{Path: filepath.Join(data, "link/evil")}),
			"remove":               do(roots, agentproto.OpRemove, agentproto.PathArgs{Path: filepath.Join(data, "link/secret.txt")}),
			"rename out":           do(roots, agentproto.OpRename, agentproto.RenameArgs{From: filepath.Join(data, "sub/ok.txt"), To: filepath.Join(data, "link/evil.txt")}),
			"wipe":                 do(roots, agentproto.OpWipe, agentproto.WipeArgs{Path: other}),
		} {
			if err == nil {
				t.Errorf("roots %v: %s was allowed", roots, name)
			}
		}
	}
	for _, p := range []string{filepath.Join(other, ".continuum/x"), filepath.Join(offered, "disk2/.continuum/x")} {
		if err := write([]string{offered}, p); err == nil {
			t.Errorf("%s is not in an offered folder", p)
		}
	}
	if ents, _ := os.ReadDir(other); len(ents) != 2 {
		t.Errorf("other was changed: %v", ents)
	}
	if b, _ := os.ReadFile(secret); string(b) != "s" {
		t.Error("secret was changed")
	}
}
