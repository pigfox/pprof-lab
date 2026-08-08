package capture

// The committed artifact shape. This is the contract between the capture
// harness and the web page: the page reads exactly this and never a raw pprof
// profile, so it needs no profile parser and no server round trip.

// ConfigJSON is the simulation config as captured, after Normalize.
type ConfigJSON struct {
	Workers       int     `json:"workers"`
	ArrivalRate   int     `json:"arrivalRate"`
	ServiceMillis int     `json:"serviceMillis"`
	QueueCapacity int     `json:"queueCapacity"`
	Policy        string  `json:"policy"`
	LifetimeSecs  int     `json:"lifetimeSeconds"`
	Capacity      float64 `json:"capacity"`
}

// ClampJSON is one ceiling having been applied on the way in. The grid is
// written to sit inside every ceiling, so this is expected to be empty — it is
// carried anyway, because an artifact that silently ran different numbers from
// the ones in the grid table is exactly the failure the live demo's clamp
// reporting exists to prevent.
type ClampJSON struct {
	Field     string `json:"field"`
	Requested string `json:"requested"`
	Applied   string `json:"applied"`
	Reason    string `json:"reason"`
}

// RunJSON is what the simulation itself reported, independent of the profilers.
//
// IT IS HERE SO THE PROFILE CAN BE CROSS-CHECKED. The block profile says how
// long the producer spent blocked; StalledMillis says the same thing counted by
// the simulation's own arithmetic. Two independent instruments that agree are
// worth far more than either alone, and when they disagree the page has the
// numbers to show it rather than a single figure nobody can audit.
type RunJSON struct {
	StopReason string `json:"stopReason"`

	ElapsedMillis int64  `json:"elapsedMillis"`
	Offered       uint64 `json:"offered"`
	Completed     uint64 `json:"completed"`
	Shed          uint64 `json:"shed"`
	Abandoned     uint64 `json:"abandoned"`

	Stalls        uint64 `json:"stalls"`
	StalledMillis int64  `json:"stalledMillis"`

	OfferedRate    float64 `json:"offeredRate"`
	CompletionRate float64 `json:"completionRate"`

	P50Millis int64 `json:"p50Millis"`
	P95Millis int64 `json:"p95Millis"`
	P99Millis int64 `json:"p99Millis"`
	MaxMillis int64 `json:"maxMillis"`

	// GoroutinesBefore is the count with the process up but no simulation
	// running; GoroutinesPeak is the highest seen while it ran.
	//
	// BOTH ARE REPORTED RATHER THAN A DELTA, because the harness's own goroutines
	// are inside these numbers and pretending otherwise would mean quietly
	// subtracting a constant a reader cannot see. The difference is the
	// simulation's cost and the reader can take it.
	GoroutinesBefore int `json:"goroutinesBefore"`
	GoroutinesPeak   int `json:"goroutinesPeak"`
}

// Trees are the four converted profiles for one capture.
//
// Explicit fields rather than a map keyed by Kind: the page reads these by name,
// and a map would let a capture ship with a tree missing and still marshal to
// something the page would render as an empty panel.
type Trees struct {
	Block     *Tree `json:"block"`
	CPU       *Tree `json:"cpu"`
	Heap      *Tree `json:"heap"`
	Goroutine *Tree `json:"goroutine"`
}

// Artifact is one grid entry, captured. One of these is written per config, and
// the page loads two of them to compare.
type Artifact struct {
	// SchemaVersion lets the page refuse an artifact it does not understand
	// rather than rendering a half-populated panel. Bumped when a field's
	// meaning changes, not when one is added.
	SchemaVersion int `json:"schemaVersion"`

	Key   string `json:"key"`
	Label string `json:"label"`
	Why   string `json:"why"`

	Config ConfigJSON  `json:"config"`
	Clamps []ClampJSON `json:"clamps"`
	Env    Env         `json:"env"`
	Run    RunJSON     `json:"run"`
	Trees  Trees       `json:"trees"`
}

// SchemaVersion is the current artifact schema.
const SchemaVersion = 1

// ManifestEntry is one row of the index the page loads first, so it can populate
// the two config pickers without fetching every artifact.
type ManifestEntry struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Why   string `json:"why"`

	// File is the artifact's filename within the same directory.
	File string `json:"file"`

	// The headline figures, duplicated here so the picker can show what a config
	// is before it is loaded. They are copied from the artifact at write time by
	// the same code that writes the artifact, so they cannot describe a different
	// capture than the file they point at.
	Policy         string `json:"policy"`
	Workers        int    `json:"workers"`
	ArrivalRate    int    `json:"arrivalRate"`
	BlockTotalNS   int64  `json:"blockTotalNanos"`
	CPUTotalNS     int64  `json:"cpuTotalNanos"`
	CPUAppFrames   int    `json:"cpuAppFrames"`
	BlockAppFrames int    `json:"blockAppFrames"`
}

// Manifest is the artifacts directory's index.
type Manifest struct {
	SchemaVersion int `json:"schemaVersion"`

	// CaptureSeconds is the fixed run length every entry shares. The page states
	// it once rather than per panel, and a comparison of two artifacts is only
	// valid because this is the same for both.
	CaptureSeconds int `json:"captureSeconds"`

	Env     Env             `json:"env"`
	Entries []ManifestEntry `json:"entries"`
}
