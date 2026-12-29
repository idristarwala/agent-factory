package learning

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

const (
	PartitionDiscovery  = "discovery"
	PartitionValidation = "validation"
	PartitionTest       = "test"
)

// HoldoutRecord is one case considered for a deterministic split.
type HoldoutRecord struct {
	ID        string
	Family    string
	Duplicate string
	CreatedAt string
	TenantID  string
}

// HoldoutSplit is an immutable discovery / validation / test partition.
type HoldoutSplit struct {
	ID             string            `json:"id"`
	DomainID       string            `json:"domain_id"`
	Seed           string            `json:"seed"`
	SnapshotHash   string            `json:"snapshot_hash"`
	Discovery      []string          `json:"discovery"`
	Validation     []string          `json:"validation"`
	Test           []string          `json:"test"`
	DiscoverySize  int               `json:"discovery_size"`
	ValidationSize int               `json:"validation_size"`
	TestSize       int               `json:"test_size"`
	Groups         int               `json:"groups"`
	Chronological  bool              `json:"chronological"`
	Assignments    map[string]string `json:"assignments"`
	CreatedAt      string            `json:"created_at,omitempty"`
}

// HoldoutUse tracks whether a validation or test partition has already been
// consumed by a hypothesis revision.
type HoldoutUse struct {
	SplitID    string `json:"split_id"`
	Hypothesis string `json:"hypothesis_id"`
	Partition  string `json:"partition"`
	Consumed   bool   `json:"consumed"`
	Reason     string `json:"reason,omitempty"`
}

// SplitHoldout groups duplicates and families, then assigns whole groups to
// discovery, validation, and test. Time-series domains split chronologically.
func SplitHoldout(domainID, seed string, records []HoldoutRecord, chronological bool) HoldoutSplit {
	if seed == "" {
		seed = domainID
	}
	groups := map[string][]HoldoutRecord{}
	order := []string{}
	for _, rec := range records {
		key := groupKey(rec)
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], rec)
	}
	sort.Strings(order)
	if chronological {
		sort.SliceStable(order, func(i, j int) bool {
			return groupTime(groups[order[i]]) < groupTime(groups[order[j]])
		})
	} else {
		sort.SliceStable(order, func(i, j int) bool {
			return groupHash(seed, order[i]) < groupHash(seed, order[j])
		})
	}
	split := HoldoutSplit{
		DomainID: domainID, Seed: seed, Chronological: chronological,
		Assignments: map[string]string{}, Groups: len(order),
		Discovery: []string{}, Validation: []string{}, Test: []string{},
	}
	n := len(order)
	for i, key := range order {
		part := PartitionDiscovery
		switch {
		case n >= 3 && i >= (2*n)/3:
			part = PartitionTest
		case n >= 2 && i >= n/2:
			part = PartitionValidation
		}
		if chronological {
			// Oldest half discovers, next quarter validates, newest quarter tests.
			switch {
			case n >= 3 && i >= (3*n)/4:
				part = PartitionTest
			case n >= 2 && i >= n/2:
				part = PartitionValidation
			default:
				part = PartitionDiscovery
			}
		}
		for _, rec := range groups[key] {
			split.Assignments[rec.ID] = part
			switch part {
			case PartitionValidation:
				split.Validation = append(split.Validation, rec.ID)
			case PartitionTest:
				split.Test = append(split.Test, rec.ID)
			default:
				split.Discovery = append(split.Discovery, rec.ID)
			}
		}
	}
	sort.Strings(split.Discovery)
	sort.Strings(split.Validation)
	sort.Strings(split.Test)
	split.DiscoverySize = len(split.Discovery)
	split.ValidationSize = len(split.Validation)
	split.TestSize = len(split.Test)
	split.SnapshotHash = snapshotHash(records)
	split.ID = "hold_" + split.SnapshotHash[:12]
	return split
}

func groupKey(rec HoldoutRecord) string {
	if rec.Family != "" {
		return "family:" + rec.Family
	}
	if rec.Duplicate != "" {
		return "dup:" + rec.Duplicate
	}
	return "case:" + rec.ID
}

func groupTime(recs []HoldoutRecord) string {
	best := ""
	for _, rec := range recs {
		if best == "" || rec.CreatedAt < best {
			best = rec.CreatedAt
		}
	}
	return best
}

func groupHash(seed, key string) string {
	sum := sha256.Sum256([]byte(seed + "\x00" + key))
	return hex.EncodeToString(sum[:])
}

func snapshotHash(records []HoldoutRecord) string {
	ids := make([]string, 0, len(records))
	for _, rec := range records {
		ids = append(ids, rec.ID+"|"+rec.Family+"|"+rec.Duplicate+"|"+rec.CreatedAt+"|"+rec.TenantID)
	}
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return hex.EncodeToString(sum[:])
}

// PartitionOf returns the assigned partition, or empty when the split is missing.
func (s HoldoutSplit) PartitionOf(caseID string) string {
	if s.Assignments == nil {
		return ""
	}
	return s.Assignments[caseID]
}

// Contains reports whether caseID is in the named partition.
func (s HoldoutSplit) Contains(partition, caseID string) bool {
	return s.PartitionOf(caseID) == partition
}

// DiscoveryLeak reports discovery or duplicate IDs that appear in a confirmation set.
func DiscoveryLeak(discovery, confirmation []string, families map[string]string, duplicates map[string]string) []string {
	blocked := map[string]bool{}
	family := map[string]bool{}
	dup := map[string]bool{}
	for _, id := range discovery {
		blocked[id] = true
		if families[id] != "" {
			family[families[id]] = true
		}
		if duplicates[id] != "" {
			dup[duplicates[id]] = true
		}
	}
	var leak []string
	for _, id := range confirmation {
		if blocked[id] || family[families[id]] || dup[duplicates[id]] {
			leak = append(leak, id)
		}
	}
	sort.Strings(leak)
	return leak
}

// ExcludeDiscovery removes discovery records, their families, and duplicates
// from a confirmation set. Origin-only exclusion remains available separately.
func ExcludeDiscovery(caseIDs, discovery []string, families map[string]string, duplicates map[string]string) []string {
	leak := map[string]bool{}
	for _, id := range DiscoveryLeak(discovery, caseIDs, families, duplicates) {
		leak[id] = true
	}
	var kept []string
	for _, id := range caseIDs {
		if !leak[id] {
			kept = append(kept, id)
		}
	}
	return kept
}

// NextHoldoutPartition returns the unused confirmation partition. Validation is
// preferred; after a revision consumes it, the final test partition is required.
func NextHoldoutPartition(split HoldoutSplit, validationConsumed bool) (string, []string, bool) {
	if !validationConsumed && len(split.Validation) > 0 {
		return PartitionValidation, append([]string{}, split.Validation...), true
	}
	if len(split.Test) > 0 {
		return PartitionTest, append([]string{}, split.Test...), true
	}
	return "", nil, false
}
