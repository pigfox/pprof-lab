package capture

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The leak scanner. THIS IS THE ONE FAILURE THAT CANNOT BE FIXED AFTER
// PUBLICATION, which is why it runs twice: once inside the capture, before an
// artifact is written to disk at all, and again as a test over everything in the
// artifacts directory.
//
// A Go profile carries FILE PATHS by default. Every sample's locations are
// symbolized with the source file they came from, and on a normal build those
// are the absolute paths of the machine that compiled the binary — which means a
// home directory, which means a username. Committing that to a public repository
// and rendering it on a public page is a disclosure, not an aesthetic problem,
// and no amount of later editing takes it back out of git history.
//
// Two independent things keep it out. The binary is built with -trimpath, so the
// paths are rewritten to module-relative form before the profile is even
// produced; and the converter emits FUNCTION NAMES ONLY, never a filename or a
// line number, so there is no field for a path to travel in. This scanner is the
// check that both of those actually held.
//
// WHAT IT PROVES AND WHAT IT DOES NOT. It proves no artifact contains an
// absolute filesystem path, this machine's hostname or username, a module-cache
// path, or a toolchain path. It does NOT prove the artifacts are free of every
// conceivable identifier — a scanner cannot know what is sensitive in general.
// It covers the disclosure this pipeline actually produces, which is paths.

// leakRule is one named pattern the scanner refuses.
type leakRule struct {
	Name    string
	Needle  string
	Explain string
}

// Leak is one rule having matched, with enough context to see what happened
// without having to open the artifact.
type Leak struct {
	File    string
	Rule    string
	Needle  string
	Explain string
	Context string
}

func (l Leak) String() string {
	return fmt.Sprintf("%s: rule %q matched %q (%s) near: %s",
		l.File, l.Rule, l.Needle, l.Explain, l.Context)
}

// minIdentifierLen is the shortest hostname or username the scanner will search
// for. A one- or two-character value would match somewhere in almost any text
// and turn the guard into noise, and a guard that cries wolf gets disabled.
const minIdentifierLen = 3

// staticRules are the leak patterns that do not depend on the machine.
//
// The JSON string-start rule is the general one and the other path rules are
// specific instances of it, kept separate so a failure report names the actual
// problem ("this is a home directory") rather than only its shape.
var staticRules = []leakRule{
	{"home-dir", "/home", "a Linux home directory, which names a user"},
	{"home-dir-macos", "/Users", "a macOS home directory, which names a user"},
	{"home-dir-root", "/root", "the root account's home directory"},
	{"mount", "/mnt", "a mount point, which describes the capture machine"},
	{"module-cache", "go/pkg/mod", "a Go module cache path, which sits under a home directory"},
	{"toolchain", "/usr/local/go", "a toolchain path, which describes the capture machine"},
	{"toolchain-lib", "/usr/lib/go", "a toolchain path, which describes the capture machine"},
	{"windows-drive", `C:\`, "a Windows absolute path"},
	{"json-absolute-path", `"/`, "a JSON string beginning with a slash, i.e. an absolute filesystem path"},
}

// contextAround returns a readable window around an offset, with newlines
// flattened so a failure prints on one line.
func contextAround(s string, at, width int) string {
	start := at - width
	if start < 0 {
		start = 0
	}
	end := at + width
	if end > len(s) {
		end = len(s)
	}
	return strings.ReplaceAll(s[start:end], "\n", " ")
}

// machineRules builds the rules that depend on where this is running: the
// hostname and the invoking username. Either may be unavailable or too short to
// search for, in which case it contributes no rule rather than a bad one.
func machineRules(hostname, username string) []leakRule {
	var out []leakRule
	if len(hostname) >= minIdentifierLen {
		out = append(out, leakRule{"hostname", hostname, "this machine's hostname"})
	}
	if len(username) >= minIdentifierLen {
		out = append(out, leakRule{"username", username, "the invoking user's name"})
	}
	return out
}

// osHostname is a seam over os.Hostname so the "the host has no name" branch
// below stays exercisable. See the seam note in capture.go.
var osHostname = os.Hostname

// currentMachineRules reads the hostname and username from the environment.
func currentMachineRules() []leakRule {
	host, err := osHostname()
	if err != nil {
		host = ""
	}
	user := os.Getenv("USER")
	if user == "" {
		user = os.Getenv("USERNAME")
	}
	return machineRules(host, user)
}

// scanWith runs a specific rule set over one artifact's bytes.
func scanWith(file string, data []byte, rules []leakRule) []Leak {
	s := string(data)
	var out []Leak
	for _, r := range rules {
		if r.Needle == "" {
			continue
		}
		if at := strings.Index(s, r.Needle); at >= 0 {
			out = append(out, Leak{
				File:    file,
				Rule:    r.Name,
				Needle:  r.Needle,
				Explain: r.Explain,
				Context: contextAround(s, at, 60),
			})
		}
	}
	return out
}

// ScanBytes checks one artifact against every rule, static and machine-derived.
func ScanBytes(file string, data []byte) []Leak {
	rules := append(append([]leakRule{}, staticRules...), currentMachineRules()...)
	return scanWith(file, data, rules)
}

// ScanResult is what a directory scan found, including how much it looked at.
//
// FILES AND BYTES ARE REPORTED so the caller can refuse a vacuous pass. A
// scanner pointed at an empty directory returns no leaks, and "no leaks" from a
// scan that read nothing is the most dangerous possible result — it is
// indistinguishable from success. The test asserts on these counts before it
// trusts the verdict.
type ScanResult struct {
	Leaks []Leak
	Files int
	Bytes int
}

// ScanDir scans every .json file in dir.
func ScanDir(dir string) (ScanResult, error) {
	var res ScanResult
	entries, err := os.ReadDir(dir)
	if err != nil {
		return res, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(full)
		if err != nil {
			return res, err
		}
		res.Files++
		res.Bytes += len(data)
		res.Leaks = append(res.Leaks, ScanBytes(e.Name(), data)...)
	}
	return res, nil
}
