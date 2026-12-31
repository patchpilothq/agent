package programs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// machine is a directory that stands for "/", owned by the test's user.
func machine(t *testing.T) *Finder {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"/usr/local/bin", "/usr/bin", "/opt"} {
		if err := os.MkdirAll(root+dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.Chmod(root, 0o755)
	return &Finder{
		Root:     root,
		Owner:    uint32(os.Getuid()),
		Timeout:  5 * time.Second,
		Packaged: func(context.Context, string) (bool, error) { return false, nil },
	}
}

func install(t *testing.T, f *Finder, path, script string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.Root+path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.Root+path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(f.Root+path, 0o755)
}

func versionOf(t *testing.T, f *Finder) string {
	t.Helper()
	found := f.Find(context.Background())
	if len(found) != 1 {
		t.Fatalf("found %+v", found)
	}
	if found[0].Version == nil {
		return "unknown"
	}
	return *found[0].Version
}

// What the released programs answer (2026-12-31).
func TestEveryProgramIsAskedForItsVersion(t *testing.T) {
	for _, c := range []struct{ path, arg, output, want string }{
		{"/usr/local/bin/k3s", "--version", "k3s version v1.32.3+k3s1 (079ffa8d)\ngo version go1.23.6", "1.32.3+k3s1"},
		{"/usr/local/bin/traefik", "version", "Version:      3.3.4\nCodename:     saintnectaire\nGo version:   go1.23.6", "3.3.4"},
		{"/usr/bin/caddy", "version", "v2.9.1 h1:OEYiZ7DbCzAWVb6TNEkjRcSCRGHVoZsJinoDR/n9oaY=", "2.9.1"},
		{"/opt/prometheus/prometheus", "--version", "prometheus, version 3.2.1 (branch: HEAD, revision: 804c49d58f3f3784c77c9c8ec17c9062092cae27)", "3.2.1"},
		{"/usr/local/bin/gitea", "--version", "Gitea version 1.23.5 built with GNU Make 4.3, go1.23.7 : bindata, sqlite", "1.23.5"},
		{"/usr/bin/caddy", "version", "(devel)", "unknown"},
		{"/usr/local/bin/k3s", "--version", "something else 1.2.3", "unknown"},
	} {
		f := machine(t)
		install(t, f, c.path, `[ "$#" = 1 ] && [ "$1" = "`+c.arg+`" ] || exit 1
cat <<'END'
`+c.output+`
END`)
		if got := versionOf(t, f); got != c.want {
			t.Errorf("%s answering %q: got %s, want %s", c.path, c.output, got, c.want)
		}
	}
}

const k3s = "/usr/local/bin/k3s"

// ran installs a K3s that leaves a file when it runs.
func ran(t *testing.T, f *Finder) (marker string) {
	marker = filepath.Join(t.TempDir(), "ran")
	install(t, f, k3s, "echo x >>"+marker+"\necho 'k3s version v1.32.3+k3s1 (x)'")
	return marker
}

func TestAProgramOthersCouldHaveChangedIsNeverRun(t *testing.T) {
	for name, change := range map[string]func(f *Finder){
		"a file its group can write":     func(f *Finder) { os.Chmod(f.Root+k3s, 0o775) },
		"a file anyone can write":        func(f *Finder) { os.Chmod(f.Root+k3s, 0o757) },
		"a directory anyone can write":   func(f *Finder) { os.Chmod(f.Root+"/usr/local/bin", 0o777) },
		"a parent its group can write":   func(f *Finder) { os.Chmod(f.Root+"/usr", 0o775) },
		"another user's file":            func(f *Finder) { f.Owner++ },
		"a file with its owner's rights": func(f *Finder) { os.Chmod(f.Root+k3s, 0o755|os.ModeSetuid) },
		"a link to a program": func(f *Finder) {
			os.Rename(f.Root+k3s, f.Root+"/opt/real")
			os.Symlink(f.Root+"/opt/real", f.Root+k3s)
		},
		"a linked directory": func(f *Finder) {
			os.Rename(f.Root+"/usr/local", f.Root+"/opt/local")
			os.Symlink(f.Root+"/opt/local", f.Root+"/usr/local")
		},
	} {
		f := machine(t)
		marker := ran(t, f)
		change(f)
		if got := versionOf(t, f); got != "unknown" {
			t.Errorf("%s: got %s", name, got)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("%s was run", name)
		}
	}
}

func TestAPackagesFileIsLeftToTheReport(t *testing.T) {
	for name, packaged := range map[string]func(context.Context, string) (bool, error){
		"owned":        func(_ context.Context, path string) (bool, error) { return path == k3s, nil },
		"dpkg failing": func(context.Context, string) (bool, error) { return false, errors.New("broken") },
	} {
		f := machine(t)
		marker := ran(t, f)
		f.Packaged = packaged
		if found := f.Find(context.Background()); len(found) != 0 {
			t.Errorf("%s: found %+v", name, found)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("%s: was run", name)
		}
	}
}

func TestAProgramIsAskedAgainOnlyWhenItsFileChanged(t *testing.T) {
	f := machine(t)
	marker := ran(t, f)
	runs := func() int64 {
		info, err := os.Stat(marker)
		if err != nil {
			return 0
		}
		return info.Size() / 2
	}
	versionOf(t, f)
	versionOf(t, f)
	if runs() != 1 {
		t.Fatalf("ran %d times", runs())
	}
	os.Chtimes(f.Root+k3s, time.Now(), time.Now().Add(time.Minute))
	versionOf(t, f)
	if runs() != 2 {
		t.Fatalf("after a change, ran %d times", runs())
	}
}

func TestASearchCutShortIsNotRemembered(t *testing.T) {
	f := machine(t)
	ran(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.Find(ctx)
	if got := versionOf(t, f); got != "1.32.3+k3s1" {
		t.Fatalf("got %s", got)
	}
}

func TestAProgramThatHangsOrFloodsIsKilled(t *testing.T) {
	for name, script := range map[string]string{
		"hangs":                     "sleep 60",
		"hangs after its answer":    "echo 'k3s version v1.32.3+k3s1 (x)'; sleep 60",
		"hangs in a child":          "sleep 60 & exit 0",
		"floods":                    "while :; do echo 'k3s version v1.32.3+k3s1 (x)'; done",
		"fails":                     "echo 'k3s version v1.32.3+k3s1 (x)'; exit 1",
		"prints an endless version": "printf 'k3s version v1.32.3'; head -c 3000 /dev/zero | tr '\\0' 1",
	} {
		f := machine(t)
		f.Timeout = 300 * time.Millisecond
		install(t, f, k3s, script)
		started := time.Now()
		if got := versionOf(t, f); got != "unknown" {
			t.Errorf("%s: got %s", name, got)
		}
		if took := time.Since(started); took > 5*time.Second {
			t.Errorf("%s: took %s", name, took)
		}
	}
}

func TestAProgramSeesNothingOfTheAgentsEnvironment(t *testing.T) {
	t.Setenv("SECRET", "1")
	f := machine(t)
	install(t, f, k3s, `[ -z "$SECRET$HOME" ] && echo "k3s version v1.32.3+k3s1 (x)"`)
	if got := versionOf(t, f); got != "1.32.3+k3s1" {
		t.Fatalf("got %s", got)
	}
}
