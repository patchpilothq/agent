package system

import (
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"sort"
	"strings"
)

// Kernel is what the running kernel contains: the options its configuration
// sets and the modules loaded now (PROTOCOL.md, "kernel"). Both are readable
// by any user.
type Kernel struct {
	Release string
	// Config maps every option set to "y" or "m" to that value; nil when no
	// configuration could be read.
	Config map[string]string
	// ConfigDigest names Config (PROTOCOL.md); empty when Config is nil.
	ConfigDigest string
	// Modules are the loaded modules' names, sorted; nil when /proc/modules
	// could not be read.
	Modules []string
}

// A kernel's configuration is a few hundred kilobytes; anything far larger
// is not one.
const maxConfig = 4 << 20

// ReadKernel reads the running kernel's facts. The configuration comes from
// /boot/config-<release>, which Debian and Ubuntu install with every kernel,
// or from /proc/config.gz where the kernel offers it.
func ReadKernel(root, release string) Kernel {
	k := Kernel{Release: release, Config: readConfig(root, release)}
	if k.Config != nil {
		k.ConfigDigest = ConfigDigest(k.Config)
	}
	k.Modules = readModules(root)
	return k
}

func readConfig(root, release string) map[string]string {
	if f, err := os.Open(root + "/boot/config-" + release); err == nil {
		defer f.Close()
		return parseConfig(f)
	}
	f, err := os.Open(root + "/proc/config.gz")
	if err != nil {
		return nil
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil
	}
	return parseConfig(gz)
}

// parseConfig keeps the options set to "y" or "m"; nil when the text holds
// none, or cannot be read whole.
func parseConfig(r io.Reader) map[string]string {
	config := map[string]string{}
	scanner := bufio.NewScanner(io.LimitReader(r, maxConfig))
	for scanner.Scan() {
		name, value, ok := strings.Cut(scanner.Text(), "=")
		if ok && strings.HasPrefix(name, "CONFIG_") && (value == "y" || value == "m") {
			config[name] = value
		}
	}
	if scanner.Err() != nil || len(config) == 0 {
		return nil
	}
	return config
}

// ConfigDigest is the SHA-256, in lowercase hex, of one "<option>=<value>"
// line per option, sorted, each ending in a line feed.
func ConfigDigest(config map[string]string) string {
	lines := make([]string, 0, len(config))
	for name, value := range config {
		lines = append(lines, name+"="+value+"\n")
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, line := range lines {
		io.WriteString(h, line)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func readModules(root string) []string {
	b, err := os.ReadFile(root + "/proc/modules")
	if err != nil {
		return nil
	}
	modules := []string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		if fields := strings.Fields(line); len(fields) > 0 && !seen[fields[0]] {
			seen[fields[0]] = true
			modules = append(modules, fields[0])
		}
	}
	sort.Strings(modules)
	return modules
}
