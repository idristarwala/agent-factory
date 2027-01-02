package obs

import (
	"time"

	"github.com/idristarwala/agent-factory/internal/redact"
)

// Discovery metrics. Labels come only from the fixed lists below, so a tenant, a
// domain, a question or a piece of data can never become a label.

var (
	investigationBounds = []float64{0.1, 0.5, 1, 5, 10, 30, 60, 300, 900, 1800, 3600, 7200}

	investigationStatuses = []string{"completed", "cancelled", "failed", "budget_exhausted", "interrupted"}
	budgetReasons         = []string{"max_wall_time", "hard_budget_cap"}
	sandboxes             = []string{SandboxStarlark, SandboxSQL}
	sandboxLimits         = []string{SandboxTimeout, SandboxMemory, SandboxSteps, SandboxRows}
)

const (
	SandboxStarlark = "starlark"
	SandboxSQL      = "sql"

	SandboxTimeout = "timeout"
	SandboxMemory  = "memory"
	SandboxSteps   = "steps"
	SandboxRows    = "rows"
)

func init() { redact.OnRedaction(IncRedaction) }

func registerDiscovery(r *Registry) {
	r.gauge("agent_factory_investigations_active", "Investigations running in this process", nil)
	r.counter("agent_factory_investigations_total", "Finished investigations by outcome", []string{"status"})
	r.histogram("agent_factory_investigation_duration_seconds", "Time from the start to the end of an investigation", []string{"status"}, investigationBounds)
	r.counter("agent_factory_investigation_budget_exhausted_total", "Investigations stopped by a limit", []string{"reason"})
	r.counter("agent_factory_sandbox_limit_total", "Sandboxed scripts and queries stopped or cut short by a limit", []string{"sandbox", "limit"})
	r.counter("agent_factory_redactions_total", "Texts and fields that had a secret removed", nil)
	r.counter("agent_factory_partition_lease_contention_total", "Partition claims refused because another worker holds the lease", nil)
	r.counter("agent_factory_partition_lease_expired_total", "Partitions taken over after another worker's lease expired", nil)
}

// fromList keeps free text out of metric labels.
func fromList(value string, allowed []string) string {
	for _, item := range allowed {
		if value == item {
			return item
		}
	}
	return "other"
}

// InvestigationStarted counts a running investigation. Call the result once, when
// it ends. Its reason counts only when the status is budget_exhausted.
func InvestigationStarted() func(status, reason string) {
	started := time.Now()
	global.addGauge("agent_factory_investigations_active", 1)
	return func(status, reason string) {
		global.addGauge("agent_factory_investigations_active", -1)
		label := fromList(status, investigationStatuses)
		global.Inc("agent_factory_investigations_total", label)
		global.Observe("agent_factory_investigation_duration_seconds", time.Since(started).Seconds(), label)
		if status == "budget_exhausted" {
			global.Inc("agent_factory_investigation_budget_exhausted_total", fromList(reason, budgetReasons))
		}
	}
}

// IncSandboxLimit counts a script or query that hit a sandbox limit.
func IncSandboxLimit(sandbox, limit string) {
	global.Inc("agent_factory_sandbox_limit_total", fromList(sandbox, sandboxes), fromList(limit, sandboxLimits))
}

func IncRedaction()                { global.Inc("agent_factory_redactions_total") }
func IncPartitionLeaseContention() { global.Inc("agent_factory_partition_lease_contention_total") }
func IncPartitionLeaseExpired()    { global.Inc("agent_factory_partition_lease_expired_total") }
