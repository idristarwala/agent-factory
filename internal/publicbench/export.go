package publicbench

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	StatusLocal     = "local"
	StatusSubmitted = "submitted"
	StatusAccepted  = "accepted"
	StatusPublished = "published"
)

// SubmissionRecord is a local artifact plus its external status. The tooling
// writes files for a person to upload. It never posts to a leaderboard.
type SubmissionRecord struct {
	ID            string             `json:"id"`
	Benchmark     string             `json:"benchmark"`
	Dataset       string             `json:"dataset"`
	Split         string             `json:"split"`
	License       string             `json:"license"`
	Synthetic     bool               `json:"synthetic"`
	Official      bool               `json:"official"`
	Status        string             `json:"status"`
	StatusLink    string             `json:"status_link,omitempty"`
	ArtifactDir   string             `json:"artifact_dir"`
	Metrics       map[string]float64 `json:"metrics,omitempty"`
	Notes         string             `json:"notes"`
	AutoSubmitted bool               `json:"auto_submitted"`
}

// ExportTSBAD writes anomaly scores and refuses synthetic official export.
func ExportTSBAD(outDir string, rows []Point, synthetic bool) (string, error) {
	if synthetic {
		return "", fmt.Errorf("synthetic fixture results cannot be exported as official TSB-AD submissions")
	}
	if err := ValidateTSBAD(rows); err != nil {
		return "", err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(outDir, "tsb_ad_scores.csv")
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	_ = w.Write([]string{"series_id", "timestamp", "score"})
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].SeriesID != rows[j].SeriesID {
			return rows[i].SeriesID < rows[j].SeriesID
		}
		return rows[i].Timestamp < rows[j].Timestamp
	})
	for _, row := range rows {
		_ = w.Write([]string{row.SeriesID, row.Timestamp, fmt.Sprintf("%.8f", row.Score)})
	}
	w.Flush()
	return path, w.Error()
}

// ValidateTSBAD rejects missing series, duplicate IDs, NaN, and mismatched timestamps.
func ValidateTSBAD(rows []Point) error {
	if len(rows) == 0 {
		return fmt.Errorf("missing series")
	}
	seen := map[string]bool{}
	lastTS := map[string]string{}
	for _, row := range rows {
		if strings.TrimSpace(row.SeriesID) == "" {
			return fmt.Errorf("missing series")
		}
		if !finite(row.Score) {
			return fmt.Errorf("NaN values")
		}
		key := row.SeriesID + "\x00" + row.Timestamp
		if seen[key] {
			return fmt.Errorf("duplicate IDs")
		}
		seen[key] = true
		if prev, ok := lastTS[row.SeriesID]; ok && row.Timestamp < prev {
			return fmt.Errorf("mismatched timestamps")
		}
		lastTS[row.SeriesID] = row.Timestamp
	}
	return nil
}

// ExportM5 writes hierarchical point and quantile forecasts.
func ExportM5(outDir string, series []SeriesForecast, synthetic bool) (string, error) {
	if synthetic {
		return "", fmt.Errorf("synthetic fixture results cannot be exported as official M5 submissions")
	}
	if err := ValidateM5(series); err != nil {
		return "", err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(outDir, "m5_forecasts.json")
	raw, err := json.MarshalIndent(series, "", "  ")
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, append(raw, '\n'), 0o644)
}

// ValidateM5 rejects missing series, duplicates, NaN, and horizon mismatch.
func ValidateM5(series []SeriesForecast) error {
	if len(series) == 0 {
		return fmt.Errorf("missing series")
	}
	seen := map[string]bool{}
	for _, s := range series {
		if s.ID == "" {
			return fmt.Errorf("missing series")
		}
		if seen[s.ID] {
			return fmt.Errorf("duplicate IDs")
		}
		seen[s.ID] = true
		if len(s.Point) == 0 {
			return fmt.Errorf("missing series")
		}
		if len(s.Actual) > 0 && len(s.Point) != len(s.Actual) {
			return fmt.Errorf("mismatched timestamps")
		}
		for _, v := range append(append([]float64{}, s.Point...), s.Actual...) {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("NaN values")
			}
		}
	}
	return nil
}

// TauSubmission is a local tau-bench artifact.
type TauSubmission struct {
	Tasks   []string          `json:"tasks"`
	Trials  int               `json:"trials"`
	Results map[string][]bool `json:"results"`
	PassHat float64           `json:"pass_hat_k"`
	Pass1   float64           `json:"pass_1"`
}

// ExportTau writes a local tau-bench report. It never contacts a leaderboard.
func ExportTau(outDir string, sub TauSubmission, synthetic bool) (string, error) {
	if synthetic {
		return "", fmt.Errorf("synthetic fixture results cannot be exported as official tau-bench submissions")
	}
	if sub.Trials <= 0 || len(sub.Tasks) == 0 {
		return "", fmt.Errorf("missing series")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(outDir, "tau_bench_submission.json")
	raw, err := json.MarshalIndent(sub, "", "  ")
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, append(raw, '\n'), 0o644)
}

// LocalRecord builds a local-only submission record.
func LocalRecord(id, benchmark, dataset, split, license, dir, notes string, synthetic bool) SubmissionRecord {
	statusNotes := notes
	if synthetic {
		statusNotes = strings.TrimSpace(notes + " Synthetic fixture; not an official leaderboard result.")
	}
	return SubmissionRecord{
		ID: id, Benchmark: benchmark, Dataset: dataset, Split: split, License: license,
		Synthetic: synthetic, Official: false, Status: StatusLocal, ArtifactDir: dir,
		Notes: statusNotes, AutoSubmitted: false,
	}
}
