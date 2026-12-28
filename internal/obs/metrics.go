package obs

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var defaultHistogramBounds = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

// Registry holds process metrics in Prometheus/OpenMetrics text form.
type Registry struct {
	mu         sync.Mutex
	counters   map[string]*counterVec
	gauges     map[string]*gaugeVec
	histograms map[string]*histogramVec
}

type counterVec struct {
	help   string
	labels []string
	values map[string]*atomic.Uint64
}

type gaugeVec struct {
	help   string
	labels []string
	values map[string]float64
}

type histogramVec struct {
	help    string
	labels  []string
	bounds  []float64
	buckets map[string]*histogram
}

type histogram struct {
	counts []uint64
	sum    float64
	count  uint64
}

var global = NewRegistry()

func NewRegistry() *Registry {
	r := &Registry{
		counters:   map[string]*counterVec{},
		gauges:     map[string]*gaugeVec{},
		histograms: map[string]*histogramVec{},
	}
	r.counter("agent_factory_check_retry_total", "Exact-check retries", nil)
	r.counter("agent_factory_check_block_total", "Exact-check blocks", nil)
	r.counter("agent_factory_provider_errors_total", "Provider call errors", []string{"provider"})
	r.counter("agent_factory_provider_429_total", "Provider HTTP 429 responses", []string{"provider"})
	r.counter("agent_factory_http_requests_total", "HTTP requests", []string{"method", "code"})
	r.histogram("agent_factory_claim_to_proposal_seconds", "Latency from work claim to proposal", nil, defaultHistogramBounds)
	r.gauge("agent_factory_work_queue_depth", "Ready and leased work items", nil)
	r.gauge("agent_factory_work_lease_age_seconds", "Age of the oldest leased work item", nil)
	r.gauge("agent_factory_active_lessons", "Active lessons", []string{"domain"})
	r.gauge("agent_factory_tokens_total", "Token spend", []string{"domain", "role"})
	return r
}

func Default() *Registry { return global }

func (r *Registry) counter(name, help string, labels []string) {
	r.counters[name] = &counterVec{help: help, labels: labels, values: map[string]*atomic.Uint64{}}
}

func (r *Registry) gauge(name, help string, labels []string) {
	r.gauges[name] = &gaugeVec{help: help, labels: labels, values: map[string]float64{}}
}

func (r *Registry) histogram(name, help string, labels []string, bounds []float64) {
	r.histograms[name] = &histogramVec{help: help, labels: labels, bounds: bounds, buckets: map[string]*histogram{}}
}

func labelKey(labels []string, values []string) string {
	if len(labels) == 0 {
		return ""
	}
	parts := make([]string, len(labels))
	for i, name := range labels {
		val := ""
		if i < len(values) {
			val = values[i]
		}
		parts[i] = name + "=" + val
	}
	return strings.Join(parts, ",")
}

func (r *Registry) Inc(name string, labels ...string) {
	r.Add(name, 1, labels...)
}

func (r *Registry) Add(name string, n uint64, labels ...string) {
	r.mu.Lock()
	vec := r.counters[name]
	r.mu.Unlock()
	if vec == nil {
		return
	}
	key := labelKey(vec.labels, labels)
	r.mu.Lock()
	c := vec.values[key]
	if c == nil {
		c = &atomic.Uint64{}
		vec.values[key] = c
	}
	r.mu.Unlock()
	c.Add(n)
}

func (r *Registry) Set(name string, value float64, labels ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	vec := r.gauges[name]
	if vec == nil {
		return
	}
	vec.values[labelKey(vec.labels, labels)] = value
}

func (r *Registry) Observe(name string, value float64, labels ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	vec := r.histograms[name]
	if vec == nil {
		return
	}
	key := labelKey(vec.labels, labels)
	h := vec.buckets[key]
	if h == nil {
		h = &histogram{counts: make([]uint64, len(vec.bounds)+1)}
		vec.buckets[key] = h
	}
	h.count++
	h.sum += value
	placed := false
	for i, bound := range vec.bounds {
		if value <= bound {
			h.counts[i]++
			placed = true
			break
		}
	}
	if !placed {
		h.counts[len(vec.bounds)]++
	}
}

func IncCheckRetry() { global.Inc("agent_factory_check_retry_total") }
func IncCheckBlock() { global.Inc("agent_factory_check_block_total") }
func IncProviderError(provider string) {
	if provider == "" {
		provider = "unknown"
	}
	global.Inc("agent_factory_provider_errors_total", provider)
}
func IncProvider429(provider string) {
	if provider == "" {
		provider = "unknown"
	}
	global.Inc("agent_factory_provider_429_total", provider)
}
func ObserveClaimToProposal(d time.Duration) {
	global.Observe("agent_factory_claim_to_proposal_seconds", d.Seconds())
}
func SetQueueDepth(n float64)     { global.Set("agent_factory_work_queue_depth", n) }
func SetLeaseAge(seconds float64) { global.Set("agent_factory_work_lease_age_seconds", seconds) }
func SetActiveLessons(domain string, n float64) {
	if domain == "" {
		domain = "all"
	}
	global.Set("agent_factory_active_lessons", n, domain)
}
func SetTokens(domain, role string, n float64) {
	if domain == "" {
		domain = "all"
	}
	if role == "" {
		role = "unknown"
	}
	global.Set("agent_factory_tokens_total", n, domain, role)
}

// WritePrometheus writes OpenMetrics/Prometheus text exposition.
func (r *Registry) WritePrometheus(w io.Writer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := make([]string, 0, len(r.counters)+len(r.gauges)+len(r.histograms))
	for name := range r.counters {
		names = append(names, name)
	}
	for name := range r.gauges {
		names = append(names, name)
	}
	for name := range r.histograms {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if vec := r.counters[name]; vec != nil {
			if _, err := fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", name, vec.help, name); err != nil {
				return err
			}
			keys := sortedKeysCounter(vec.values)
			if len(keys) == 0 && len(vec.labels) == 0 {
				if _, err := fmt.Fprintf(w, "%s 0\n", name); err != nil {
					return err
				}
				continue
			}
			for _, key := range keys {
				if _, err := fmt.Fprintf(w, "%s%s %d\n", name, formatLabels(vec.labels, key), vec.values[key].Load()); err != nil {
					return err
				}
			}
			continue
		}
		if vec := r.gauges[name]; vec != nil {
			if _, err := fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n", name, vec.help, name); err != nil {
				return err
			}
			keys := sortedKeysFloat(vec.values)
			if len(keys) == 0 && len(vec.labels) == 0 {
				if _, err := fmt.Fprintf(w, "%s 0\n", name); err != nil {
					return err
				}
				continue
			}
			for _, key := range keys {
				if _, err := fmt.Fprintf(w, "%s%s %s\n", name, formatLabels(vec.labels, key), formatFloat(vec.values[key])); err != nil {
					return err
				}
			}
			continue
		}
		vec := r.histograms[name]
		if vec == nil {
			continue
		}
		if _, err := fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s histogram\n", name, vec.help, name); err != nil {
			return err
		}
		keys := sortedKeysHist(vec.buckets)
		if len(keys) == 0 {
			keys = []string{""}
			vec.buckets[""] = &histogram{counts: make([]uint64, len(vec.bounds)+1)}
		}
		for _, key := range keys {
			h := vec.buckets[key]
			var cumulative uint64
			for i, bound := range vec.bounds {
				cumulative += h.counts[i]
				if _, err := fmt.Fprintf(w, "%s_bucket%s %d\n", name, formatLabels(append(append([]string{}, vec.labels...), "le"), joinKey(key, formatFloat(bound))), cumulative); err != nil {
					return err
				}
			}
			cumulative += h.counts[len(vec.bounds)]
			if _, err := fmt.Fprintf(w, "%s_bucket%s %d\n", name, formatLabels(append(append([]string{}, vec.labels...), "le"), joinKey(key, "+Inf")), cumulative); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "%s_sum%s %s\n%s_count%s %d\n", name, formatLabels(vec.labels, key), formatFloat(h.sum), name, formatLabels(vec.labels, key), h.count); err != nil {
				return err
			}
		}
	}
	_, err := io.WriteString(w, "# EOF\n")
	return err
}

func joinKey(key, extra string) string {
	if key == "" {
		return "le=" + extra
	}
	return key + ",le=" + extra
}

func formatLabels(names []string, key string) string {
	if len(names) == 0 || key == "" {
		return ""
	}
	parts := strings.Split(key, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		name, val, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		out = append(out, name+`="`+escapeLabel(val)+`"`)
	}
	if len(out) == 0 {
		return ""
	}
	return "{" + strings.Join(out, ",") + "}"
}

func escapeLabel(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	return strings.ReplaceAll(v, `"`, `\"`)
}

func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func sortedKeysCounter(m map[string]*atomic.Uint64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeysFloat(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeysHist(m map[string]*histogram) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
