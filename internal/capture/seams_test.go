package capture

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"testing"
)

// Tests that drive the branches behind the seams. Each of these is a real
// statement in production code that a working machine never reaches, and leaving
// them unexercised would mean the error handling has never once been run.

var errSeam = errors.New("seam failure")

func TestLookupTreeReportsAWriteFailure(t *testing.T) {
	orig := profileWriteTo
	profileWriteTo = func(*pprof.Profile, io.Writer, int) error { return errSeam }
	defer func() { profileWriteTo = orig }()

	_, err := lookupTree("goroutine", KindGoroutine)
	if !errors.Is(err, errSeam) {
		t.Errorf("error = %v, want it to wrap the seam failure", err)
	}
}

// TestCollectTreesReportsEachProfilesFailure walks every branch in collectTrees
// by failing the profile writer, which takes out block, heap and goroutine in
// turn as each becomes the first to be attempted.
func TestCollectTreesReportsEachProfilesFailure(t *testing.T) {
	// A valid, empty CPU profile so the CPU branch succeeds and the failure
	// lands on the runtime-read profiles that follow it.
	cpu := emptyCPUProfileBytes(t)

	orig := profileWriteTo
	defer func() { profileWriteTo = orig }()

	for _, failOn := range []string{"block", "heap", "goroutine"} {
		profileWriteTo = func(p *pprof.Profile, w io.Writer, debug int) error {
			if p.Name() == failOn {
				return errSeam
			}
			return orig(p, w, debug)
		}
		_, err := collectTrees(cpu)
		if !errors.Is(err, errSeam) {
			t.Errorf("failing %q: error = %v, want the seam failure", failOn, err)
		}
	}
}

// emptyCPUProfileBytes produces a parseable CPU profile with no samples.
func emptyCPUProfileBytes(t *testing.T) []byte {
	t.Helper()
	var b strings.Builder
	if err := pprof.StartCPUProfile(&noopWriter{&b}); err != nil {
		t.Fatal(err)
	}
	pprof.StopCPUProfile()
	// StartCPUProfile writes into the writer; capture it properly instead.
	var buf writerBuffer
	if err := pprof.StartCPUProfile(&buf); err != nil {
		t.Fatal(err)
	}
	pprof.StopCPUProfile()
	return buf.data
}

type noopWriter struct{ b *strings.Builder }

func (n *noopWriter) Write(p []byte) (int, error) { return n.b.Write(p) }

type writerBuffer struct{ data []byte }

func (w *writerBuffer) Write(p []byte) (int, error) {
	w.data = append(w.data, p...)
	return len(p), nil
}

func TestWriteReportsAMarshalFailure(t *testing.T) {
	orig := marshalJSON
	marshalJSON = func(any) ([]byte, error) { return nil, errSeam }
	defer func() { marshalJSON = orig }()

	_, err := Write(t.TempDir(), &Artifact{Key: "k"})
	if !errors.Is(err, errSeam) {
		t.Errorf("error = %v, want the seam failure", err)
	}
}

func TestWriteManifestReportsAMarshalFailure(t *testing.T) {
	orig := marshalJSON
	marshalJSON = func(any) ([]byte, error) { return nil, errSeam }
	defer func() { marshalJSON = orig }()

	_, err := WriteManifest(t.TempDir(), nil)
	if !errors.Is(err, errSeam) {
		t.Errorf("error = %v, want the seam failure", err)
	}
}

func TestCurrentMachineRulesSurvivesAHostWithNoName(t *testing.T) {
	orig := osHostname
	osHostname = func() (string, error) { return "", errSeam }
	defer func() { osHostname = orig }()

	t.Setenv("USER", "someuser")
	rules := currentMachineRules()
	for _, r := range rules {
		if r.Name == "hostname" {
			t.Errorf("a hostname rule was built from a failed lookup: %+v", r)
		}
	}
	// The username rule must still be there — one lookup failing must not take
	// the other identifier's protection down with it.
	var sawUser bool
	for _, r := range rules {
		if r.Name == "username" {
			sawUser = true
		}
	}
	if !sawUser {
		t.Error("the username rule was lost when the hostname lookup failed")
	}
}

func TestScanWithSkipsAnEmptyNeedle(t *testing.T) {
	rules := []leakRule{{Name: "empty", Needle: "", Explain: "should be skipped"}}
	if leaks := scanWith("t.json", []byte("anything at all"), rules); len(leaks) != 0 {
		t.Errorf("an empty needle produced %d leaks", len(leaks))
	}
}

func TestRunOneReportsAProfilerAlreadyRunning(t *testing.T) {
	var buf writerBuffer
	if err := pprof.StartCPUProfile(&buf); err != nil {
		t.Fatal(err)
	}
	defer pprof.StopCPUProfile()

	_, err := RunOne(t.Context(), shortEntry("t-busy", "block"))
	if err == nil {
		t.Fatal("RunOne started a second CPU profile")
	}
	if !strings.Contains(err.Error(), "cpu profile") {
		t.Errorf("error = %v, want it to name the CPU profile", err)
	}
}

// TestRunOneReportsAProfileConversionFailure covers the one branch in RunOne
// that a healthy machine never takes: the simulation ran fine and a profile
// could not be turned into a tree afterwards.
func TestRunOneReportsAProfileConversionFailure(t *testing.T) {
	orig := profileWriteTo
	profileWriteTo = func(p *pprof.Profile, w io.Writer, debug int) error {
		if p.Name() == "block" {
			return errSeam
		}
		return orig(p, w, debug)
	}
	defer func() { profileWriteTo = orig }()

	_, err := RunOne(t.Context(), shortEntry("t-convert", "block"))
	if !errors.Is(err, errSeam) {
		t.Errorf("error = %v, want the seam failure", err)
	}
}

func TestWriteRefusesWhenTheDirectoryIsAFile(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	art := &Artifact{Key: "k", Clamps: clampsJSON(nil),
		Trees: Trees{Block: &Tree{Root: &Node{Name: "root"}}, CPU: &Tree{Root: &Node{Name: "root"}}}}
	if _, err := Write(blocker, art); err == nil {
		t.Error("writing into a path that is a file returned no error")
	}
}
