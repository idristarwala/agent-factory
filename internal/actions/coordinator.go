package actions

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/store"
)

const coordinatorLockKind = "coordinator_lock"
const coordinatorLockID = "tenant"

// PolicyEffect describes one directional policy change on an entity scope.
// Opposing directions (e.g. "increase" vs "decrease") on the same conflict group
// and overlapping entities are flagged as contradictory.
type PolicyEffect struct {
	ConflictGroup string `json:"conflict_group"`
	Direction     string `json:"direction"`
	Parameter     string `json:"parameter,omitempty"`
}

// InterventionProposal describes a finding-driven intervention submitted to the
// Coordinator for conflict detection, resource arbitration, and experiment isolation.
type InterventionProposal struct {
	ID             string              `json:"id"`
	DomainID       string              `json:"domain_id"`
	FindingID      string              `json:"finding_id,omitempty"`
	ActionID       string              `json:"action_id,omitempty"`
	Target         string              `json:"target,omitempty"`
	Priority       int                 `json:"priority,omitempty"`
	Entities       map[string][]string `json:"entities,omitempty"`
	ResourceClaims map[string]float64  `json:"resource_claims,omitempty"`
	PolicyEffects  []PolicyEffect      `json:"policy_effects,omitempty"`
	ExperimentID   string              `json:"experiment_id,omitempty"`
	Status         string              `json:"status,omitempty"` // active, completed, superseded
	CreatedAt      string              `json:"created_at,omitempty"`
}

// ResourcePool defines a shared finite capacity pool (such as constrained supply
// or a shared budget pool) contested across concurrent interventions.
type ResourcePool struct {
	ID       string  `json:"id"`
	DomainID string  `json:"domain_id"`
	Capacity float64 `json:"capacity"`
	Unit     string  `json:"unit,omitempty"`
}

// ExperimentLock reserves disjoint treatment and control entity sets so concurrent
// experiments or unrelated interventions cannot contaminate experimental groups.
type ExperimentLock struct {
	ID              string   `json:"id"`
	DomainID        string   `json:"domain_id"`
	EntityDimension string   `json:"entity_dimension"`
	TreatmentIDs    []string `json:"treatment_ids"`
	ControlIDs      []string `json:"control_ids"`
	Active          bool     `json:"active"`
	CreatedAt       string   `json:"created_at,omitempty"`
	ExpiresAt       string   `json:"expires_at,omitempty"`
}

// ConflictFinding describes one detected cross-intervention or experiment conflict.
type ConflictFinding struct {
	Kind       string `json:"kind"` // entity_overlap, contradictory_policy, resource_contention, experiment_contamination
	WithID     string `json:"with_id"`
	Scope      string `json:"scope"`
	Reason     string `json:"reason"`
	Resolution string `json:"resolution"` // blocked, flagged, superseded
}

// Coordinator detects multi-intervention conflicts, arbitrates shared resources,
// and enforces experiment-isolation locks backed by the tenant-scoped Store.
type Coordinator struct {
	Store             *store.Store
	Clock             clock.Clock
	ResolveByPriority bool
}

func (c *Coordinator) now() time.Time {
	if c != nil && c.Clock != nil {
		return c.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

// RegisterPool creates or updates a shared resource capacity pool.
func (c *Coordinator) RegisterPool(pool ResourcePool) error {
	if strings.TrimSpace(pool.ID) == "" {
		return fmt.Errorf("resource pool id is required")
	}
	if math.IsNaN(pool.Capacity) || math.IsInf(pool.Capacity, 0) || pool.Capacity < 0 {
		return fmt.Errorf("resource pool capacity must be a finite non-negative number")
	}
	return c.Store.Put("resource_pool", pool.ID, pool)
}

// AcquireExperimentLock reserves disjoint treatment and control entity sets.
// Returns blocking conflicts if treatment and control overlap internally, with
// any active lock on the same entity dimension, or with any active intervention.
func (c *Coordinator) AcquireExperimentLock(lock ExperimentLock) ([]ConflictFinding, error) {
	if strings.TrimSpace(lock.ID) == "" {
		lock.ID = ids.New("explock")
	}
	if strings.TrimSpace(lock.EntityDimension) == "" {
		return nil, fmt.Errorf("entity_dimension is required")
	}
	if internal := intersectSlices(lock.TreatmentIDs, lock.ControlIDs); len(internal) > 0 {
		return []ConflictFinding{{
			Kind:       "experiment_contamination",
			WithID:     lock.ID,
			Scope:      lock.EntityDimension + ":" + strings.Join(internal, ","),
			Reason:     "treatment and control groups share entities",
			Resolution: "blocked",
		}}, fmt.Errorf("experiment %s has overlapping treatment and control entities: %s", lock.ID, strings.Join(internal, ","))
	}
	if lock.CreatedAt == "" {
		lock.CreatedAt = clock.Format(c.now())
	}
	lock.Active = true

	var conflicts []ConflictFinding
	err := c.Store.Tx(func(tx *sql.Tx) error {
		if err := c.Store.LockTenantKeyTx(tx, coordinatorLockKind, coordinatorLockID); err != nil {
			return err
		}
		activeLocks, err := c.activeExperimentLocksTx(tx)
		if err != nil {
			return err
		}
		activeProps, err := c.activeProposalsTx(tx)
		if err != nil {
			return err
		}
		incoming := unionSlices(lock.TreatmentIDs, lock.ControlIDs)
		for _, existing := range activeLocks {
			if existing.ID == lock.ID || existing.EntityDimension != lock.EntityDimension {
				continue
			}
			overlap := intersectSlices(incoming, unionSlices(existing.TreatmentIDs, existing.ControlIDs))
			if len(overlap) > 0 {
				conflicts = append(conflicts, ConflictFinding{
					Kind:       "experiment_contamination",
					WithID:     existing.ID,
					Scope:      lock.EntityDimension + ":" + strings.Join(overlap, ","),
					Reason:     fmt.Sprintf("entities overlap active experiment %s", existing.ID),
					Resolution: "blocked",
				})
			}
		}
		// Reject acquiring an experiment lock on entities already being modified by an active intervention.
		for _, prop := range activeProps {
			if prop.ExperimentID != "" && prop.ExperimentID == lock.ID {
				continue
			}
			propIDs := prop.Entities[lock.EntityDimension]
			if len(propIDs) == 0 {
				// Missing locked dimension applies to all entities in that dimension.
				conflicts = append(conflicts, ConflictFinding{
					Kind:       "experiment_contamination",
					WithID:     prop.ID,
					Scope:      lock.EntityDimension + ":*",
					Reason:     fmt.Sprintf("active intervention %s omits %s and applies across all entities", prop.ID, lock.EntityDimension),
					Resolution: "blocked",
				})
				continue
			}
			if overlap := intersectSlices(incoming, propIDs); len(overlap) > 0 {
				conflicts = append(conflicts, ConflictFinding{
					Kind:       "experiment_contamination",
					WithID:     prop.ID,
					Scope:      lock.EntityDimension + ":" + strings.Join(overlap, ","),
					Reason:     fmt.Sprintf("entities overlap active intervention %s", prop.ID),
					Resolution: "blocked",
				})
			}
		}
		if len(conflicts) > 0 {
			return fmt.Errorf("experiment %s conflicts with %d active lock(s) or intervention(s)", lock.ID, len(conflicts))
		}
		return c.Store.PutTx(tx, "experiment_lock", lock.ID, lock)
	})
	return conflicts, err
}

// ReleaseExperimentLock marks an experiment lock inactive so its entities can be reused.
func (c *Coordinator) ReleaseExperimentLock(experimentID string) error {
	raw, err := c.Store.Get("experiment_lock", experimentID)
	if err != nil {
		return err
	}
	if raw == nil {
		return fmt.Errorf("unknown experiment lock %s", experimentID)
	}
	lock, err := decode[ExperimentLock](raw)
	if err != nil {
		return err
	}
	lock.Active = false
	return c.Store.Put("experiment_lock", lock.ID, lock)
}

// Evaluate checks a proposed intervention against all active interventions,
// shared resource pools, and active experiment locks of the tenant without mutating state.
func (c *Coordinator) Evaluate(prop InterventionProposal) (bool, []ConflictFinding, error) {
	var ok bool
	var conflicts []ConflictFinding
	err := c.Store.Tx(func(tx *sql.Tx) error {
		activeProps, err := c.activeProposalsTx(tx)
		if err != nil {
			return err
		}
		activeLocks, err := c.activeExperimentLocksTx(tx)
		if err != nil {
			return err
		}
		pools, err := c.resourcePoolsTx(tx)
		if err != nil {
			return err
		}
		var evalErr error
		ok, conflicts, evalErr = c.evaluateAgainst(prop, activeProps, activeLocks, pools)
		return evalErr
	})
	return ok, conflicts, err
}

// Commit evaluates and, when no blocking conflicts remain, atomically records the
// active intervention proposal under a tenant-scoped transaction lock.
func (c *Coordinator) Commit(prop InterventionProposal) ([]ConflictFinding, error) {
	var conflicts []ConflictFinding
	err := c.Store.Tx(func(tx *sql.Tx) error {
		var commitErr error
		conflicts, commitErr = c.CommitTx(tx, &prop)
		return commitErr
	})
	return conflicts, err
}

// CommitTx performs serialized conflict checking and persists the active proposal
// inside caller-owned tx (so ExecuteIntervention can consume authorization and
// claim the coordinator slot atomically in one transaction).
func (c *Coordinator) CommitTx(tx *sql.Tx, prop *InterventionProposal) ([]ConflictFinding, error) {
	if prop == nil {
		return nil, fmt.Errorf("intervention proposal is required")
	}
	if strings.TrimSpace(prop.ID) == "" {
		prop.ID = ids.New("intv")
	}
	if prop.CreatedAt == "" {
		prop.CreatedAt = clock.Format(c.now())
	}
	prop.Status = "active"

	if err := c.Store.LockTenantKeyTx(tx, coordinatorLockKind, coordinatorLockID); err != nil {
		return nil, err
	}
	if existingRaw, err := c.Store.GetTxForUpdate(tx, "intervention_proposal", prop.ID); err != nil {
		return nil, err
	} else if existingRaw != nil {
		existing, decErr := decode[InterventionProposal](existingRaw)
		if decErr != nil {
			return nil, fmt.Errorf("decode existing intervention_proposal %s: %w", prop.ID, decErr)
		}
		if existing.ActionID != prop.ActionID || (existing.ActionID == "" && existing.Status == "active") {
			return nil, fmt.Errorf("intervention proposal id %s already belongs to another action (%s)", prop.ID, existing.ActionID)
		}
	}
	activeProps, err := c.activeProposalsTx(tx)
	if err != nil {
		return nil, err
	}
	activeLocks, err := c.activeExperimentLocksTx(tx)
	if err != nil {
		return nil, err
	}
	pools, err := c.resourcePoolsTx(tx)
	if err != nil {
		return nil, err
	}
	ok, found, err := c.evaluateAgainst(*prop, activeProps, activeLocks, pools)
	if err != nil {
		return found, err
	}
	if !ok {
		return found, fmt.Errorf("intervention %s blocked by %d conflict(s)", prop.ID, len(found))
	}
	supersededIDs := map[string]bool{}
	for _, cf := range found {
		if cf.Resolution == "superseded" && cf.WithID != "" {
			supersededIDs[cf.WithID] = true
		}
	}
	for _, existing := range activeProps {
		if supersededIDs[existing.ID] {
			existing.Status = "superseded"
			if err := c.Store.PutTx(tx, "intervention_proposal", existing.ID, existing); err != nil {
				return found, err
			}
		}
	}
	if err := c.Store.PutTx(tx, "intervention_proposal", prop.ID, *prop); err != nil {
		return found, err
	}
	return found, nil
}

// Complete releases an active intervention's entity and resource claims.
func (c *Coordinator) Complete(proposalID string) error {
	if strings.TrimSpace(proposalID) == "" {
		return nil
	}
	raw, err := c.Store.Get("intervention_proposal", proposalID)
	if err != nil {
		return err
	}
	if raw == nil {
		return fmt.Errorf("unknown intervention proposal %s", proposalID)
	}
	prop, err := decode[InterventionProposal](raw)
	if err != nil {
		return err
	}
	prop.Status = "completed"
	return c.Store.Put("intervention_proposal", prop.ID, prop)
}

func (c *Coordinator) evaluateAgainst(prop InterventionProposal, activeProps []InterventionProposal, activeLocks []ExperimentLock, pools map[string]ResourcePool) (bool, []ConflictFinding, error) {
	var conflicts []ConflictFinding
	blocked := false

	// Validate resource claims strictly up front (refuse NaN, Inf, negative, unknown pools).
	poolKeys := make([]string, 0, len(prop.ResourceClaims))
	for k := range prop.ResourceClaims {
		poolKeys = append(poolKeys, k)
	}
	sort.Strings(poolKeys)
	for _, poolKey := range poolKeys {
		reqAmt := prop.ResourceClaims[poolKey]
		if math.IsNaN(reqAmt) || math.IsInf(reqAmt, 0) || reqAmt < 0 {
			return false, nil, fmt.Errorf("invalid resource claim %.4f on pool %q: must be finite and non-negative", reqAmt, poolKey)
		}
		if _, ok := pools[poolKey]; !ok {
			return false, nil, fmt.Errorf("unknown resource pool %q", poolKey)
		}
	}

	// 1. Experiment-isolation check across the entire tenant (all domains):
	// an intervention outside a locked experiment cannot touch locked entities
	// or omit the locked dimension (which applies to all entities).
	for _, lock := range activeLocks {
		if prop.ExperimentID != "" && prop.ExperimentID == lock.ID {
			continue
		}
		propIDs := prop.Entities[lock.EntityDimension]
		if len(propIDs) == 0 {
			blocked = true
			conflicts = append(conflicts, ConflictFinding{
				Kind:       "experiment_contamination",
				WithID:     lock.ID,
				Scope:      lock.EntityDimension + ":*",
				Reason:     fmt.Sprintf("intervention omits %s while experiment %s holds a lock on that dimension", lock.EntityDimension, lock.ID),
				Resolution: "blocked",
			})
			continue
		}
		overlap := intersectSlices(propIDs, unionSlices(lock.TreatmentIDs, lock.ControlIDs))
		if len(overlap) > 0 {
			blocked = true
			conflicts = append(conflicts, ConflictFinding{
				Kind:       "experiment_contamination",
				WithID:     lock.ID,
				Scope:      lock.EntityDimension + ":" + strings.Join(overlap, ","),
				Reason:     fmt.Sprintf("intervention targets entities locked by experiment %s", lock.ID),
				Resolution: "blocked",
			})
		}
	}

	// 2. Cross-domain entity overlap & contradictory policy changes against active proposals.
	superseded := map[string]bool{}
	for _, existing := range activeProps {
		if existing.ID == prop.ID {
			continue
		}
		overlaps := overlappingEntities(prop.Entities, existing.Entities)
		if len(overlaps) == 0 {
			continue
		}
		scopeDesc := formatOverlaps(overlaps)
		if contra := contradictoryEffects(prop.PolicyEffects, existing.PolicyEffects); contra != "" {
			if c.ResolveByPriority && prop.Priority > existing.Priority {
				superseded[existing.ID] = true
				conflicts = append(conflicts, ConflictFinding{
					Kind:       "contradictory_policy",
					WithID:     existing.ID,
					Scope:      scopeDesc,
					Reason:     contra + " (superseded by higher priority)",
					Resolution: "superseded",
				})
			} else {
				blocked = true
				conflicts = append(conflicts, ConflictFinding{
					Kind:       "contradictory_policy",
					WithID:     existing.ID,
					Scope:      scopeDesc,
					Reason:     contra,
					Resolution: "blocked",
				})
			}
			continue
		}
		conflicts = append(conflicts, ConflictFinding{
			Kind:       "entity_overlap",
			WithID:     existing.ID,
			Scope:      scopeDesc,
			Reason:     "overlapping entity scope with active intervention",
			Resolution: "flagged",
		})
	}

	// 3. Shared resource-pool contention check across all domains of the tenant.
	for _, poolKey := range poolKeys {
		reqAmt := prop.ResourceClaims[poolKey]
		if reqAmt == 0 {
			continue
		}
		pool := pools[poolKey]
		used := 0.0
		var holders []string
		for _, existing := range activeProps {
			if existing.ID == prop.ID || superseded[existing.ID] {
				continue
			}
			if amt := existing.ResourceClaims[poolKey]; amt > 0 {
				if math.IsNaN(amt) || math.IsInf(amt, 0) {
					return false, nil, fmt.Errorf("corrupted resource claim on active proposal %s for pool %q", existing.ID, poolKey)
				}
				used += amt
				holders = append(holders, existing.ID)
			}
		}
		if used+reqAmt > pool.Capacity {
			blocked = true
			conflicts = append(conflicts, ConflictFinding{
				Kind:       "resource_contention",
				WithID:     strings.Join(holders, ","),
				Scope:      poolKey,
				Reason:     fmt.Sprintf("requested %.2f + allocated %.2f exceeds pool capacity %.2f", reqAmt, used, pool.Capacity),
				Resolution: "blocked",
			})
		}
	}

	return !blocked, conflicts, nil
}

func (c *Coordinator) activeProposalsTx(tx *sql.Tx) ([]InterventionProposal, error) {
	rows, err := c.Store.FindTx(tx, "intervention_proposal", "status", "active")
	if err != nil {
		return nil, err
	}
	var out []InterventionProposal
	for _, raw := range rows {
		p, err := decode[InterventionProposal](raw)
		if err != nil {
			return nil, fmt.Errorf("decode intervention_proposal: %w", err)
		}
		if p.Status != "active" {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (c *Coordinator) activeExperimentLocksTx(tx *sql.Tx) ([]ExperimentLock, error) {
	rows, err := c.Store.ListTx(tx, "experiment_lock", 0, 0)
	if err != nil {
		return nil, err
	}
	now := c.now()
	var out []ExperimentLock
	for _, raw := range rows {
		lock, err := decode[ExperimentLock](raw)
		if err != nil {
			return nil, fmt.Errorf("decode experiment_lock: %w", err)
		}
		if !lock.Active {
			continue
		}
		if lock.ExpiresAt != "" {
			if exp, err := clock.Parse(lock.ExpiresAt); err == nil && !exp.After(now) {
				continue
			}
		}
		out = append(out, lock)
	}
	return out, nil
}

func (c *Coordinator) resourcePoolsTx(tx *sql.Tx) (map[string]ResourcePool, error) {
	rows, err := c.Store.ListTx(tx, "resource_pool", 0, 0)
	if err != nil {
		return nil, err
	}
	out := make(map[string]ResourcePool, len(rows))
	for _, raw := range rows {
		pool, err := decode[ResourcePool](raw)
		if err != nil {
			return nil, fmt.Errorf("decode resource_pool: %w", err)
		}
		out[pool.ID] = pool
	}
	return out, nil
}

func overlappingEntities(a, b map[string][]string) map[string][]string {
	// An empty entity map means the proposal is unconstrained and applies to all entities.
	if len(a) == 0 || len(b) == 0 {
		return map[string][]string{"*": {"*"}}
	}
	sharedDims := 0
	out := map[string][]string{}
	for dim, aIDs := range a {
		bIDs, ok := b[dim]
		if !ok || len(aIDs) == 0 || len(bIDs) == 0 {
			continue
		}
		sharedDims++
		common := intersectSlices(aIDs, bIDs)
		if len(common) == 0 {
			return nil
		}
		out[dim] = common
	}
	// If the two proposals share no dimension keys at all (e.g. one scopes by
	// store and the other scopes by sku across all stores), they implicitly overlap.
	if sharedDims == 0 {
		return map[string][]string{"*": {"*"}}
	}
	return out
}

func formatOverlaps(overlaps map[string][]string) string {
	dims := make([]string, 0, len(overlaps))
	for dim := range overlaps {
		dims = append(dims, dim)
	}
	sort.Strings(dims)
	parts := make([]string, 0, len(dims))
	for _, dim := range dims {
		parts = append(parts, dim+":"+strings.Join(overlaps[dim], ","))
	}
	return strings.Join(parts, ";")
}

func contradictoryEffects(a, b []PolicyEffect) string {
	for _, ea := range a {
		for _, eb := range b {
			if ea.ConflictGroup == "" || !strings.EqualFold(ea.ConflictGroup, eb.ConflictGroup) {
				continue
			}
			da := strings.ToLower(strings.TrimSpace(ea.Direction))
			db := strings.ToLower(strings.TrimSpace(eb.Direction))
			if da != "" && db != "" && da != db {
				return fmt.Sprintf("contradictory %s effects: %s vs %s", ea.ConflictGroup, da, db)
			}
		}
	}
	return ""
}

func intersectSlices(a, b []string) []string {
	set := make(map[string]bool, len(b))
	for _, item := range b {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			set[trimmed] = true
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, item := range a {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" && set[trimmed] && !seen[trimmed] {
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	sort.Strings(out)
	return out
}

func unionSlices(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			trimmed := strings.TrimSpace(item)
			if trimmed != "" && !seen[trimmed] {
				seen[trimmed] = true
				out = append(out, trimmed)
			}
		}
	}
	sort.Strings(out)
	return out
}
