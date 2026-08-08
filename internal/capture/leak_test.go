package capture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The leak guard's own tests. A guard against disclosure has to be shown to
// FIRE, not merely to pass — a scanner with a broken needle passes every clean
// input exactly as convincingly as a working one.

func TestScanBytesCatchesEveryStaticRule(t *testing.T) {
	cases := map[string]string{
		"home-dir":           `{"n":"/home/someone/src/lab.go"}`,
		"home-dir-macos":     `{"n":"/Users/someone/src/lab.go"}`,
		"home-dir-root":      `{"n":"/root/lab.go"}`,
		"mount":              `{"n":"/mnt/build/lab.go"}`,
		"module-cache":       `{"n":"pkg/go/pkg/mod/github.com/x@v1/y.go"}`,
		"toolchain":          `{"n":"/usr/local/go/src/runtime/proc.go"}`,
		"toolchain-lib":      `{"n":"/usr/lib/go/src/runtime/proc.go"}`,
		"windows-drive":      `{"n":"C:\\src\\lab.go"}`,
		"json-absolute-path": `{"n":"/anything"}`,
	}
	for rule, payload := range cases {
		leaks := ScanBytes("t.json", []byte(payload))
		if len(leaks) == 0 {
			t.Errorf("rule %q: scanner found nothing in %s", rule, payload)
			continue
		}
		var hit bool
		for _, l := range leaks {
			if l.Rule == rule {
				hit = true
			}
		}
		if !hit {
			t.Errorf("rule %q did not fire on %s (got %v)", rule, payload, leaks)
		}
	}
}

// TestScanBytesPassesARealisticArtifactShape proves the scanner is not simply
// refusing everything. A guard that fails on all input is as useless as one that
// passes on all input, and only testing the failure direction cannot tell them
// apart.
func TestScanBytesPassesARealisticArtifactShape(t *testing.T) {
	clean := `{"kind":"block","unit":"nanoseconds","root":{"n":"root","c":[` +
		`{"n":"github.com/pigfox/pprof-lab/internal/backpressurelab.(*Lab).produce","t":1},` +
		`{"n":"sync.(*Cond).Wait","t":2},{"n":"runtime.selectgo","t":3},` +
		`{"n":"internal/runtime/syscall/linux.Syscall6","t":4}]}}`
	if leaks := ScanBytes("t.json", []byte(clean)); len(leaks) > 0 {
		t.Errorf("scanner rejected a clean artifact: %v", leaks)
	}
}

// TestPackagePathsAreNotMistakenForFilesystemPaths pins the distinction the
// scanner has to make. A Go frame name is full of slashes and is not a path;
// only a slash at the START of a JSON string is one. Getting this wrong in the
// permissive direction ships a disclosure, and getting it wrong in the strict
// direction makes every artifact unshippable.
func TestPackagePathsAreNotMistakenForFilesystemPaths(t *testing.T) {
	for _, frame := range []string{
		"github.com/google/pprof/profile.Parse",
		"internal/runtime/syscall/linux.Syscall6",
		"github.com/pigfox/pprof-lab/internal/capture.RunOne",
	} {
		payload := `{"n":"` + frame + `"}`
		if leaks := ScanBytes("t.json", []byte(payload)); len(leaks) > 0 {
			t.Errorf("package path %q was flagged: %v", frame, leaks)
		}
	}
}

func TestMachineRulesSkipShortOrAbsentIdentifiers(t *testing.T) {
	if got := machineRules("", ""); len(got) != 0 {
		t.Errorf("empty identifiers produced %d rules, want 0", len(got))
	}
	if got := machineRules("ab", "cd"); len(got) != 0 {
		t.Errorf("two-character identifiers produced %d rules, want 0", len(got))
	}
	got := machineRules("buildbox", "peter")
	if len(got) != 2 {
		t.Fatalf("got %d rules, want 2", len(got))
	}
	if got[0].Name != "hostname" || got[1].Name != "username" {
		t.Errorf("unexpected rule names: %+v", got)
	}
}

func TestMachineRulesFireOnHostnameAndUsername(t *testing.T) {
	rules := machineRules("buildbox", "peter")
	leaks := scanWith("t.json", []byte(`{"note":"captured on buildbox by peter"}`), rules)
	if len(leaks) != 2 {
		t.Fatalf("got %d leaks, want 2: %v", len(leaks), leaks)
	}
}

func TestCurrentMachineRulesReadsTheEnvironment(t *testing.T) {
	t.Setenv("USER", "")
	t.Setenv("USERNAME", "fallbackuser")
	rules := currentMachineRules()
	var sawUser bool
	for _, r := range rules {
		if r.Name == "username" && r.Needle == "fallbackuser" {
			sawUser = true
		}
	}
	if !sawUser {
		t.Errorf("USERNAME fallback was not used: %+v", rules)
	}
}

func TestContextAroundClampsAndFlattens(t *testing.T) {
	s := "abc\ndef\nghi"
	got := contextAround(s, 4, 100)
	if strings.Contains(got, "\n") {
		t.Errorf("context still contains a newline: %q", got)
	}
	if got != "abc def ghi" {
		t.Errorf("context = %q, want the whole flattened string", got)
	}
	if mid := contextAround(s, 5, 1); len(mid) == 0 {
		t.Error("a narrow window returned nothing")
	}
}

func TestLeakStringNamesFileRuleAndReason(t *testing.T) {
	l := Leak{File: "a.json", Rule: "home-dir", Needle: "/home", Explain: "why", Context: "ctx"}
	s := l.String()
	for _, want := range []string{"a.json", "home-dir", "/home", "why", "ctx"} {
		if !strings.Contains(s, want) {
			t.Errorf("Leak.String() = %q, missing %q", s, want)
		}
	}
}

func TestScanDirCountsWhatItRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "clean.json"), []byte(`{"n":"runtime.selectgo"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dirty.json"), []byte(`{"n":"/home/x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Neither of these must be read: one is not JSON, one is a directory.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("/home/ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.json"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := ScanDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 2 {
		t.Errorf("scanned %d files, want 2", res.Files)
	}
	if res.Bytes == 0 {
		t.Error("scanned 0 bytes")
	}
	// "/home/x" trips two rules at once — home-dir and json-absolute-path — and
	// both firing is correct: the specific rule names the problem and the general
	// one is the backstop. What matters is that every leak came from the dirty
	// file and none from the clean one.
	if len(res.Leaks) == 0 {
		t.Fatal("no leaks found in a directory containing a home directory")
	}
	for _, l := range res.Leaks {
		if l.File != "dirty.json" {
			t.Errorf("leak reported against %q, want only dirty.json: %v", l.File, l)
		}
	}
}

func TestScanDirReportsAMissingDirectory(t *testing.T) {
	if _, err := ScanDir(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("scanning a missing directory returned no error")
	}
}

func TestScanDirReportsAnUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root, which can read a 0o000 file")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "locked.json")
	if err := os.WriteFile(p, []byte("{}"), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := ScanDir(dir); err == nil {
		t.Error("scanning an unreadable file returned no error")
	}
}
