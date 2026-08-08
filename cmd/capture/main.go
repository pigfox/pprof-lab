// Command capture runs the committed grid and writes one artifact per config.
//
// Run it with no arguments and it drives the whole grid; it does that by
// re-executing ITSELF once per entry rather than by looping in-process, because
// Go's block and heap profiles accumulate for the life of a process and a second
// config captured in the same process inherits the first one's records. See the
// note at the top of internal/capture/capture.go — this was measured, not
// assumed.
//
//	capture                 # the whole grid, one child process per entry
//	capture -key=<grid key> # one entry, in this process (what the children run)
//	capture -list           # print the grid keys and exit
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/pigfox/pprof-lab/internal/capture"
)

func main() {
	var (
		key  = flag.String("key", "", "capture one grid entry, in this process")
		dir  = flag.String("dir", "artifacts", "directory to write artifacts into")
		list = flag.Bool("list", false, "print the grid keys and exit")
	)
	flag.Parse()

	if *list {
		for _, k := range capture.Keys() {
			fmt.Println(k)
		}
		return
	}

	if err := run(*key, *dir); err != nil {
		fmt.Fprintln(os.Stderr, "capture:", err)
		os.Exit(1)
	}
}

func run(key, dir string) error {
	if key != "" {
		return captureOne(key, dir)
	}
	return driveGrid(dir)
}

// captureOne runs a single entry in this process. This is what each child does.
func captureOne(key, dir string) error {
	e, ok := capture.ByKey(key)
	if !ok {
		return fmt.Errorf("no grid entry with key %q", key)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	fmt.Printf("  capturing %-24s workers=%d rate=%d/s policy=%-11s ...\n",
		e.Key, e.Config.Workers, e.Config.ArrivalRate, e.Config.Policy)

	art, err := capture.RunOne(context.Background(), e)
	if err != nil {
		return err
	}
	n, err := capture.Write(dir, art)
	if err != nil {
		return err
	}

	fmt.Printf("  wrote %-28s %7d bytes   block=%dms cpu=%dms cpuAppFrames=%d blockAppFrames=%d\n",
		capture.ArtifactFile(e.Key), n,
		art.Trees.Block.Total/1e6, art.Trees.CPU.Total/1e6,
		art.Trees.CPU.AppFrames, art.Trees.Block.AppFrames)
	return nil
}

// driveGrid re-execs this binary once per grid entry, then builds the manifest
// from what the children wrote and scans the whole directory.
func driveGrid(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate self: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	fmt.Printf("grid: %d configs, %ds each, one process per config\n",
		len(capture.Grid), capture.CaptureSeconds)

	for _, e := range capture.Grid {
		cmd := exec.Command(self, "-key="+e.Key, "-dir="+dir)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("capture %s: %w", e.Key, err)
		}
	}

	arts, err := readArtifacts(dir)
	if err != nil {
		return err
	}
	mn, err := capture.WriteManifest(dir, arts)
	if err != nil {
		return err
	}
	fmt.Printf("wrote %-28s %7d bytes\n", capture.ManifestFile, mn)

	// The same scan the test runs, reported here so a capture that would fail the
	// gate says so at capture time rather than at commit time.
	res, err := capture.ScanDir(dir)
	if err != nil {
		return err
	}
	if len(res.Leaks) > 0 {
		for _, l := range res.Leaks {
			fmt.Fprintln(os.Stderr, "LEAK:", l)
		}
		return fmt.Errorf("%d path leak(s) in %s", len(res.Leaks), dir)
	}
	fmt.Printf("leak scan: %d files, %d bytes, 0 leaks\n", res.Files, res.Bytes)

	total := 0
	for _, a := range arts {
		total += sizeOf(dir, capture.ArtifactFile(a.Key))
	}
	total += mn
	fmt.Printf("artifacts total: %d bytes (%.1f KB)\n", total, float64(total)/1024)
	return nil
}

// readArtifacts loads every artifact named by the grid, in grid order.
//
// IT READS BY GRID KEY rather than by listing the directory, so a stale file
// from a removed grid entry cannot silently enter the manifest — the manifest
// describes the grid, and anything in the directory that the grid does not name
// is reported by the orphan test rather than absorbed here.
func readArtifacts(dir string) ([]*capture.Artifact, error) {
	var out []*capture.Artifact
	for _, e := range capture.Grid {
		name := capture.ArtifactFile(e.Key)
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		var a capture.Artifact
		if err := json.Unmarshal(data, &a); err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		out = append(out, &a)
	}
	return out, nil
}

func sizeOf(dir, name string) int {
	fi, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		return 0
	}
	return int(fi.Size())
}
