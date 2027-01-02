package discovery

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/economics"
)

type Pattern struct {
	Mechanism string
	Slice     map[string]any
	Onset     string
	Support   int
	PValue    float64
	Effect    float64
	QueryKind string
	Query     string
	Measure   string
	SliceKeys []string
	Path      string
	// LevelShift marks a regime finding whose p-value came from levelShiftTest.
	// Every other p-value is recomputed from the records.
	LevelShift bool
	// BeforeLevel and AfterLevel are the series means on each side of a level
	// shift. Holdout confirmation requires the later rows to stay near AfterLevel.
	BeforeLevel float64
	AfterLevel  float64
	// EventOver marks an event that clearly started and stopped before the
	// holdout, so later rows cannot repeat it. See endedEvent.
	EventOver bool
	// SQLSchema is the SQL layout this finding was executed against. Holdout
	// and replication reuse it instead of rebuilding aliases from other rows.
	SQLSchema SQLSchema
	// Basis is set when the readings are not one plain column compared with the
	// other rows.
	Basis *Basis
	// Statement is what the agent says it found, in its own words.
	Statement string
	// Impact is what the finding is worth, or why nobody can say.
	Impact *economics.Impact `json:",omitempty"`
	// Checks are the verification stages this finding went through.
	Checks []FindingCheck

	// computed holds the rows a values query returned and readings the part that is
	// tested, both for the rows of the discovery run.
	computed, readings []map[string]any
	peers              *peerFit
	// alsoWrong are the slices with a supported finding on the same kind of value.
	// They do not show what is normal.
	alsoWrong []map[string]any
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func asFloatVal(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case int64:
		return float64(t)
	default:
		f, _ := strconv.ParseFloat(asString(v), 64)
		return f
	}
}

func parseTS(v any) time.Time {
	s := asString(v)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z", "2006-01-02 15:04:05"} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts
		}
	}
	return time.Time{}
}

func recordsByTable(records []map[string]any) map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for _, rec := range records {
		table := asString(rec["table"])
		if table == "" {
			table = "records"
		}
		out[table] = append(out[table], rec)
	}
	return out
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
