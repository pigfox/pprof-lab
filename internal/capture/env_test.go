package capture

import (
	"runtime"
	"strings"
	"testing"
)

func TestArchAndOSLabelsMapKnownAndPassThroughUnknown(t *testing.T) {
	arch := map[string]string{"amd64": "x86-64", "386": "x86", "arm64": "ARM64", "riscv64": "riscv64"}
	for in, want := range arch {
		if got := archLabel(in); got != want {
			t.Errorf("archLabel(%q) = %q, want %q", in, got, want)
		}
	}
	oses := map[string]string{"linux": "Linux", "darwin": "macOS", "windows": "Windows", "plan9": "plan9"}
	for in, want := range oses {
		if got := osLabel(in); got != want {
			t.Errorf("osLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMachineClassReadsAsASentence(t *testing.T) {
	if got := machineClass(8, "amd64", "linux"); got != "8 logical CPUs, x86-64 Linux" {
		t.Errorf("machineClass = %q", got)
	}
	if got := machineClass(1, "arm64", "darwin"); got != "1 logical CPU, ARM64 macOS" {
		t.Errorf("singular machineClass = %q", got)
	}
}

func TestCurrentEnvReportsThisProcess(t *testing.T) {
	e := CurrentEnv()
	if e.GoVersion != runtime.Version() {
		t.Errorf("GoVersion = %q, want %q", e.GoVersion, runtime.Version())
	}
	if e.GOOS != runtime.GOOS || e.GOARCH != runtime.GOARCH {
		t.Errorf("GOOS/GOARCH = %s/%s", e.GOOS, e.GOARCH)
	}
	if e.GOMAXPROCS != runtime.GOMAXPROCS(0) {
		t.Errorf("GOMAXPROCS = %d", e.GOMAXPROCS)
	}
	if e.LogicalCPUs != runtime.NumCPU() {
		t.Errorf("LogicalCPUs = %d", e.LogicalCPUs)
	}
	if e.MachineClass == "" {
		t.Error("MachineClass is empty")
	}
}

func TestCurrentEnvDefaultsGOGCWhenUnset(t *testing.T) {
	t.Setenv("GOGC", "")
	if got := CurrentEnv().GOGC; got != defaultGOGC {
		t.Errorf("GOGC = %q with the variable unset, want %q", got, defaultGOGC)
	}
	t.Setenv("GOGC", "off")
	if got := CurrentEnv().GOGC; got != "off" {
		t.Errorf("GOGC = %q, want the configured value", got)
	}
}

// TestEnvNamesNoMachine is the shipping requirement, asserted rather than
// assumed. These structs are committed and rendered publicly, so the absence of
// an identifier is a property worth a test rather than a habit worth trusting.
func TestEnvNamesNoMachine(t *testing.T) {
	e := CurrentEnv()
	for _, field := range []string{e.GoVersion, e.GOOS, e.GOARCH, e.GOGC, e.MachineClass} {
		if strings.Contains(field, "/") && !strings.Contains(field, "go1.") {
			t.Errorf("env field %q contains a path separator", field)
		}
	}
	if strings.Contains(e.MachineClass, "/") {
		t.Errorf("MachineClass %q contains a path separator", e.MachineClass)
	}
}
