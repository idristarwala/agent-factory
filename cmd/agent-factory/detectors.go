package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
)

func runDetectors(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("detectors", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domain := fs.String("domain", "", "domain id")
	retire := fs.String("retire", "", "id of an active detector to retire")
	restore := fs.String("restore", "", "id of a detector to restore")
	version := fs.Int("version", 0, "historical version number to restore (with --restore)")
	reason := fs.String("reason", "", "reason for retiring a detector")
	asJSON := fs.Bool("json", false, "print detectors and versions as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domain == "" {
		fmt.Fprintln(stderr, "usage: agent-factory detectors --domain ID [--retire DETECTOR_ID --reason TEXT | --restore DETECTOR_ID --version N] [--json]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	owner, err := f.LocalOwner()
	switch {
	case err != nil:
	case *retire != "":
		err = f.RetireDetector(owner, *domain, *retire, *reason)
	case *restore != "":
		if *version <= 0 {
			fmt.Fprintln(stderr, "--restore requires --version N (> 0)")
			return 2
		}
		_, err = f.RestoreDetectorVersion(owner, *domain, *restore, *version)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	active, versions, err := f.ListDetectors(*domain)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"domain_id": *domain,
			"detectors": active,
			"versions":  versions,
		})
		return 0
	}
	fmt.Fprintf(stdout, "Active detectors (%d):\n", len(active))
	for _, det := range active {
		fmt.Fprintf(stdout, "  - %s v%d [%s] mechanism=%s status=%s\n", det.ID, det.Version, det.Kind, det.Mechanism, det.Status)
	}
	fmt.Fprintf(stdout, "Version history (%d):\n", len(versions))
	for _, det := range versions {
		fmt.Fprintf(stdout, "  - %s v%d [%s] mechanism=%s status=%s\n", det.ID, det.Version, det.Kind, det.Mechanism, det.Status)
	}
	return 0
}
