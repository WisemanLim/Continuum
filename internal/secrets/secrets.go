// Package secrets keeps credentials out of the database (FR-S06): macOS Keychain (`security`), Linux Secret
// Service (`secret-tool`), Windows Credential Locker (PasswordVault via PowerShell); a 0600 JSON file when no
// OS store is available (headless servers, containers).
package secrets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// ErrNotFound is returned for a missing secret.
var ErrNotFound = errors.New("secret not found")

// Store saves secrets by key.
type Store interface {
	Name() string
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

// Open picks a backend: CONTINUUM_SECRETS=keychain|file, default keychain when the OS tool works.
// service namespaces the entries (one per controller id).
func Open(service, fileDir string) Store {
	file := &File{Path: filepath.Join(fileDir, "secrets.json")}
	switch os.Getenv("CONTINUUM_SECRETS") {
	case "file":
		return file
	}
	if k := OSStore(service); k != nil {
		return k
	}
	return file
}

// OSStore returns the OS keychain backend, or nil when its tool is missing.
func OSStore(service string) Store {
	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("security"); err == nil {
			return &macKeychain{service: service}
		}
	case "linux":
		if _, err := exec.LookPath("secret-tool"); err == nil && os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
			return &secretTool{service: service}
		}
	case "windows":
		if _, err := exec.LookPath("powershell"); err == nil {
			return &winVault{service: service}
		}
	}
	return nil
}

func run(stdin string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	return strings.TrimRight(out.String(), "\r\n"), wrap(err, errb.String())
}

func wrap(err error, stderr string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr))
}

// ---- macOS Keychain ----

type macKeychain struct{ service string }

func (k *macKeychain) Name() string { return "macos-keychain" }
func (k *macKeychain) Get(key string) (string, error) {
	v, err := run("", "security", "find-generic-password", "-s", k.service, "-a", key, "-w")
	if err != nil {
		if strings.Contains(err.Error(), "could not be found") || strings.Contains(err.Error(), "exit status 44") {
			return "", ErrNotFound
		}
		return "", err
	}
	return v, nil
}
func (k *macKeychain) Set(key, value string) error {
	// -U updates an existing item; the value goes through argv only for the `security` process itself
	_, err := run("", "security", "add-generic-password", "-U", "-s", k.service, "-a", key, "-l", "Continuum "+key, "-w", value)
	return err
}
func (k *macKeychain) Delete(key string) error {
	_, err := run("", "security", "delete-generic-password", "-s", k.service, "-a", key)
	if err != nil && strings.Contains(err.Error(), "could not be found") {
		return nil
	}
	return err
}

// ---- Linux Secret Service ----

type secretTool struct{ service string }

func (s *secretTool) Name() string { return "secret-service" }
func (s *secretTool) Get(key string) (string, error) {
	v, err := run("", "secret-tool", "lookup", "service", s.service, "key", key)
	if err != nil || v == "" {
		return "", ErrNotFound
	}
	return v, nil
}
func (s *secretTool) Set(key, value string) error {
	_, err := run(value, "secret-tool", "store", "--label", "Continuum "+key, "service", s.service, "key", key)
	return err
}
func (s *secretTool) Delete(key string) error {
	_, err := run("", "secret-tool", "clear", "service", s.service, "key", key)
	return err
}

// ---- Windows Credential Locker ----

type winVault struct{ service string }

const vaultPrelude = `[void][Windows.Security.Credentials.PasswordVault,Windows.Security.Credentials,ContentType=WindowsRuntime]; $v = New-Object Windows.Security.Credentials.PasswordVault;`

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func (w *winVault) Name() string { return "windows-credential-locker" }
func (w *winVault) Get(key string) (string, error) {
	v, err := run("", "powershell", "-NoProfile", "-Command", vaultPrelude+fmt.Sprintf(`$c = $v.Retrieve(%s, %s); $c.RetrievePassword(); $c.Password`, psQuote(w.service), psQuote(key)))
	if err != nil {
		return "", ErrNotFound
	}
	return v, nil
}
func (w *winVault) Set(key, value string) error {
	w.Delete(key)
	_, err := run(value, "powershell", "-NoProfile", "-Command", vaultPrelude+fmt.Sprintf(`$p = [Console]::In.ReadToEnd(); $v.Add((New-Object Windows.Security.Credentials.PasswordCredential(%s, %s, $p)))`, psQuote(w.service), psQuote(key)))
	return err
}
func (w *winVault) Delete(key string) error {
	run("", "powershell", "-NoProfile", "-Command", vaultPrelude+fmt.Sprintf(`try { $v.Remove($v.Retrieve(%s, %s)) } catch {}`, psQuote(w.service), psQuote(key)))
	return nil
}

// ---- file fallback ----

// File stores secrets in a 0600 JSON file.
type File struct {
	Path string
	mu   sync.Mutex
}

func (f *File) Name() string { return "file" }

func (f *File) load() map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(f.Path); err == nil {
		json.Unmarshal(b, &m)
	}
	return m
}

func (f *File) save(m map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	tmp := f.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.Path)
}

func (f *File) Get(key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.load()[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (f *File) Set(key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.load()
	m[key] = value
	return f.save(m)
}

func (f *File) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.load()
	delete(m, key)
	return f.save(m)
}
