// Package programs finds the few well-known server programs that are often
// installed without apt, and asks each for its version (PROTOCOL.md,
// "programs"). The names, the places and the arguments are fixed here;
// nothing of them comes from the server.
package programs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

// Program is one found program. Version is nil when it could not be asked,
// or did not answer with one.
type Program struct {
	Name    string  `json:"name"`
	Path    string  `json:"path"`
	Version *string `json:"version"`
}

// known is every program the agent looks for: the one argument it is run
// with, and where its answer names the version.
var known = []struct {
	name, arg string
	version   *regexp.Regexp
}{
	{"k3s", "--version", regexp.MustCompile(`^k3s version v(\S+)`)},
	{"traefik", "version", regexp.MustCompile(`(?m)^Version:\s+v?(\S+)`)},
	{"caddy", "version", regexp.MustCompile(`^v(\S+)`)},
	{"prometheus", "--version", regexp.MustCompile(`^prometheus, version (\S+)`)},
	{"gitea", "--version", regexp.MustCompile(`(?i)^gitea version v?(\S+)`)},
}

// versionShape is what the server reads as a version.
var versionShape = regexp.MustCompile(`^\d{1,9}\.\d{1,9}\.\d{1,9}[0-9A-Za-z.+-]{0,64}$`)

const (
	maxOutput  = 4096
	retryAfter = time.Hour
)

// Paths are the files the agent looks at, for noticing that one changed.
func Paths() []string {
	var paths []string
	for _, k := range known {
		paths = append(paths, places(k.name)...)
	}
	return paths
}

func places(name string) []string {
	return []string{"/usr/local/bin/" + name, "/usr/bin/" + name, "/opt/" + name + "/" + name}
}

// Finder finds the programs, and remembers each one's answer until its file
// changes. It is not safe for use from several goroutines at once.
type Finder struct {
	// Tests set these: a directory to look in instead of "/", the user the
	// files must belong to instead of root, how long a program may take, and
	// whether a file came with a package.
	Root     string
	Owner    uint32
	Timeout  time.Duration
	Packaged func(ctx context.Context, path string) (bool, error)

	answers map[string]answer
}

type answer struct {
	size     int64
	modified time.Time
	version  *string
	asked    time.Time
}

// Find returns the programs on the machine that no package brought: those a
// package did are in the report already.
func (f *Finder) Find(ctx context.Context) []Program {
	if f.answers == nil {
		f.answers = map[string]answer{}
	}
	if f.Timeout == 0 {
		f.Timeout = 10 * time.Second
	}
	if f.Packaged == nil {
		f.Packaged = packaged
	}
	found := []Program{}
	for _, k := range known {
		for _, path := range places(k.name) {
			info, err := os.Stat(f.Root + path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if owned, err := f.Packaged(ctx, path); err != nil || owned {
				continue
			}
			p := Program{Name: k.name, Path: path}
			if f.trusted(path) == nil {
				p.Version = f.ask(ctx, path, info, k.arg, k.version)
			}
			found = append(found, p)
		}
	}
	return found
}

// trusted refuses a program anyone but root could have put there or changed:
// the file and every directory above it must belong to root, be writable by
// nobody else and be no link.
func (f *Finder) trusted(path string) error {
	for at := path; ; at = filepath.Dir(at) {
		info, err := os.Lstat(f.Root + at)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		switch {
		case at == path && !info.Mode().IsRegular(), at != path && !info.IsDir():
			return fmt.Errorf("%s is a link or no regular file", at)
		case !ok || stat.Uid != f.Owner:
			return fmt.Errorf("%s belongs to another user", at)
		case info.Mode().Perm()&0o022 != 0:
			return fmt.Errorf("%s can be written by others", at)
		case info.Mode()&(fs.ModeSetuid|fs.ModeSetgid) != 0 && at == path:
			return fmt.Errorf("%s runs with another user's rights", at)
		}
		if at == "/" {
			return nil
		}
	}
}

// ask returns the program's own version. An answer stands until the file
// changes; a program that gave none is asked again an hour later, as one
// can be too slow while the machine starts.
func (f *Finder) ask(ctx context.Context, path string, info fs.FileInfo, arg string, version *regexp.Regexp) *string {
	if a, ok := f.answers[path]; ok && a.size == info.Size() && a.modified.Equal(info.ModTime()) &&
		(a.version != nil || time.Since(a.asked) < retryAfter) {
		return a.version
	}
	a := answer{size: info.Size(), modified: info.ModTime(), asked: time.Now()}
	if out, err := run(ctx, f.Timeout, f.Root+path, arg); err == nil {
		if m := version.FindSubmatch(out); m != nil && versionShape.Match(m[1]) {
			v := string(m[1])
			a.version = &v
		}
	}
	// An agent that stops or lost its connection learned nothing.
	if ctx.Err() == nil {
		f.answers[path] = a
	}
	return a.version
}

// run starts the program with one argument, no environment and no input,
// and returns the first maxOutput bytes it writes. One that writes more or
// takes longer is killed, with whatever it started.
func run(ctx context.Context, timeout time.Duration, path, arg string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, arg)
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second

	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer read.Close()
	cmd.Stdout = write
	err = cmd.Start()
	write.Close()
	if err != nil {
		return nil, err
	}
	// A process that left the group could hold the pipe open past the kill.
	read.SetReadDeadline(time.Now().Add(timeout + time.Second))
	out, err := io.ReadAll(io.LimitReader(read, maxOutput+1))
	if len(out) > maxOutput {
		err = errors.New("more output than a version")
	}
	if err != nil {
		cancel()
	}
	return out, errors.Join(err, cmd.Wait())
}

// packaged asks dpkg whether a package brought the file: it exits 1 when
// none did.
func packaged(ctx context.Context, path string) (bool, error) {
	err := exec.CommandContext(ctx, "dpkg", "-S", path).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	default:
		return false, err
	}
}
