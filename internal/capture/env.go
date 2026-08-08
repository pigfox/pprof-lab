package capture

import (
	"fmt"
	"os"
	"runtime"
)

// defaultGOGC is what the Go runtime uses when GOGC is unset. It is written here
// as a string because that is how it is reported — the artifact records what the
// collector was configured with, and "100" and "unset" are the same setting.
const defaultGOGC = "100"

// Env is the machine and toolchain a capture ran on.
//
// IT NAMES A CLASS OF MACHINE, NEVER A MACHINE. There is no hostname, no user,
// no path and no serial number in this struct, and that is a shipping
// requirement rather than a preference: these artifacts are committed to a
// public repository and rendered on a public page. A profile is a remarkably
// good exfiltration vector if nobody looks — it carries file paths by default,
// and a file path carries a home directory.
//
// What a reader actually needs in order to judge a figure is the shape of the
// machine, not its identity: how many cores were available to the scheduler,
// what the collector was set to, and which toolchain built the binary. All of
// that is here and none of it identifies anyone.
type Env struct {
	// GoVersion is the toolchain that built the capture binary.
	GoVersion string `json:"goVersion"`

	// GOOS and GOARCH as the runtime reports them, unmapped, for exactness.
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`

	// GOMAXPROCS is the scheduler's parallelism at capture time. It matters more
	// than the CPU count for a concurrency profile: it is the number that bounds
	// how many goroutines can actually run at once.
	GOMAXPROCS int `json:"gomaxprocs"`

	// GOGC is the collector setting, as configured. "100" when GOGC is unset,
	// because that is the value the runtime then uses.
	GOGC string `json:"gogc"`

	// LogicalCPUs is runtime.NumCPU.
	LogicalCPUs int `json:"logicalCPUs"`

	// MachineClass is the one-line anonymized description rendered on the page
	// beside every figure, e.g. "8 logical CPUs, x86-64 Linux".
	MachineClass string `json:"machineClass"`
}

// archLabel maps a GOARCH to the name a reader recognizes. An unmapped value is
// returned unchanged rather than guessed at — reporting "arm64" is honest, and
// inventing a pretty name for an arch this has never run on is not.
func archLabel(goarch string) string {
	switch goarch {
	case "amd64":
		return "x86-64"
	case "386":
		return "x86"
	case "arm64":
		return "ARM64"
	}
	return goarch
}

// osLabel maps a GOOS to its display name, with the same unmapped-passthrough
// rule as archLabel.
func osLabel(goos string) string {
	switch goos {
	case "linux":
		return "Linux"
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	}
	return goos
}

// machineClass builds the anonymized one-liner from a CPU count and the target.
func machineClass(cpus int, goarch, goos string) string {
	unit := "logical CPUs"
	if cpus == 1 {
		unit = "logical CPU"
	}
	return fmt.Sprintf("%d %s, %s %s", cpus, unit, archLabel(goarch), osLabel(goos))
}

// CurrentEnv reads the environment this process is running in.
func CurrentEnv() Env {
	gogc := os.Getenv("GOGC")
	if gogc == "" {
		gogc = defaultGOGC
	}
	cpus := runtime.NumCPU()
	return Env{
		GoVersion:    runtime.Version(),
		GOOS:         runtime.GOOS,
		GOARCH:       runtime.GOARCH,
		GOMAXPROCS:   runtime.GOMAXPROCS(0),
		GOGC:         gogc,
		LogicalCPUs:  cpus,
		MachineClass: machineClass(cpus, runtime.GOARCH, runtime.GOOS),
	}
}
