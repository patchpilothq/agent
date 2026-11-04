package system

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReadsTheRunningKernelsConfigurationAndModules(t *testing.T) {
	k := ReadKernel("testdata/debian", "6.1.0-25-amd64")
	want := map[string]string{"CONFIG_NET": "y", "CONFIG_INET": "y", "CONFIG_NF_TABLES": "m", "CONFIG_E1000E": "m"}
	if !reflect.DeepEqual(k.Config, want) {
		t.Fatalf("config %v", k.Config)
	}
	if k.ConfigDigest != ConfigDigest(want) || len(k.ConfigDigest) != 64 {
		t.Fatalf("digest %q", k.ConfigDigest)
	}
	if !reflect.DeepEqual(k.Modules, []string{"ext4", "nf_tables", "nfnetlink"}) {
		t.Fatalf("modules %v", k.Modules)
	}
}

func TestTheConfigDigestIsTheSortedLines(t *testing.T) {
	got := ConfigDigest(map[string]string{"CONFIG_B": "y", "CONFIG_A": "m"})
	sum := sha256.Sum256([]byte("CONFIG_A=m\nCONFIG_B=y\n"))
	if got != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest %s", got)
	}
}

func TestWithoutBootConfigTheKernelsOwnCopyIsRead(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "proc"), 0o755)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Write([]byte("CONFIG_NET=y\nCONFIG_VC4=m\n"))
	gz.Close()
	os.WriteFile(filepath.Join(root, "proc", "config.gz"), buf.Bytes(), 0o644)

	k := ReadKernel(root, "6.18.50+rpt-rpi-v8")
	if !reflect.DeepEqual(k.Config, map[string]string{"CONFIG_NET": "y", "CONFIG_VC4": "m"}) {
		t.Fatalf("config %v", k.Config)
	}
}

func TestWhatCannotBeReadIsUnknownNotEmpty(t *testing.T) {
	k := ReadKernel(t.TempDir(), "6.1.0-25-amd64")
	if k.Config != nil || k.ConfigDigest != "" || k.Modules != nil {
		t.Fatalf("got %+v", k)
	}
	if k.Release != "6.1.0-25-amd64" {
		t.Fatalf("release %q", k.Release)
	}
}
