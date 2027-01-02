package obs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	maxHeldSpans    = 4096
	maxHeldPerTrace = 512
	maxErrorTraces  = 1024
	maxResources    = 1024
)

// traceRoutes is the file named by AGENT_FACTORY_TRACE_ROUTES.
type traceRoutes struct {
	Tenants map[string]tenantRoute `json:"tenants"`
	Domains map[string]domainRoute `json:"domains"`
}

type tenantRoute struct {
	// Endpoint is the tenant's own OTLP backend. Without one, the tenant uses
	// the shared backend.
	Endpoint string `json:"endpoint"`
	Protocol string `json:"protocol"`
	// HeadersEnv names the environment variable that holds the headers, so that
	// no credential is written in the file.
	HeadersEnv     string `json:"headers_env"`
	CaptureContent *bool  `json:"capture_content"`
}

type domainRoute struct {
	CaptureContent *bool `json:"capture_content"`
}

func loadRoutes(path string) (traceRoutes, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return traceRoutes{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return traceRoutes{}, err
	}
	var routes traceRoutes
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&routes); err != nil {
		return traceRoutes{}, fmt.Errorf("read %s: %w", path, err)
	}
	return routes, nil
}

type contentPolicy struct {
	all     bool
	tenants map[string]bool
	domains map[string]bool
}

func (r traceRoutes) contentPolicy() contentPolicy {
	p := contentPolicy{all: envBool("AGENT_FACTORY_TRACE_CONTENT", false), tenants: map[string]bool{}, domains: map[string]bool{}}
	for id, route := range r.Tenants {
		if route.CaptureContent != nil {
			p.tenants[id] = *route.CaptureContent
		}
	}
	for id, route := range r.Domains {
		if route.CaptureContent != nil {
			p.domains[id] = *route.CaptureContent
		}
	}
	return p
}

// CapturesContent reports whether spans in ctx may hold prompts, replies and
// tool arguments. It is off by default. A tenant or domain that turns it off
// always wins over one that turns it on.
func CapturesContent(ctx context.Context) bool {
	if contentForbidden(ctx) {
		return false
	}
	p := current.Load().content
	tenant, hasTenant := p.tenants[Tenant(ctx)]
	domain, hasDomain := p.domains[Domain(ctx)]
	if (hasTenant && !tenant) || (hasDomain && !domain) {
		return false
	}
	return p.all || tenant || domain
}

// router is the span processor. It redacts each span, decides which backend may
// receive it, and holds unsampled spans in case their trace has an error.
type router struct {
	shared  *destination
	tenants map[string]*destination
	// broken holds tenants whose own backend could not be set up. Their spans are
	// dropped rather than sent to the shared backend.
	broken map[string]bool
	// closed is set when the routes file is unreadable, so nobody knows which
	// tenants have a backend of their own.
	closed bool
	keep   bool

	mu       sync.Mutex
	held     map[trace.TraceID][]sdktrace.ReadOnlySpan
	order    []trace.TraceID
	heldSize int
	failed   map[trace.TraceID]bool
	failures []trace.TraceID

	resMu     sync.Mutex
	resources map[[2]string]*resource.Resource
}

func newRouter(shared sdktrace.SpanExporter, routes traceRoutes, closed, keep bool) *router {
	r := &router{
		tenants: map[string]*destination{}, broken: map[string]bool{}, closed: closed, keep: keep,
		held: map[trace.TraceID][]sdktrace.ReadOnlySpan{}, failed: map[trace.TraceID]bool{},
		resources: map[[2]string]*resource.Resource{},
	}
	if shared != nil {
		r.shared = newDestination(shared)
	}
	for id, route := range routes.Tenants {
		if strings.TrimSpace(route.Endpoint) == "" {
			continue
		}
		headers := ""
		if route.HeadersEnv != "" {
			headers = os.Getenv(route.HeadersEnv)
			if strings.TrimSpace(headers) == "" {
				slog.Error("tenant trace route is missing its headers; its spans are dropped", "tenant_id", id, "headers_env", route.HeadersEnv)
				r.broken[id] = true
				continue
			}
		}
		exporter, err := otlpExporter(route.Endpoint, route.Protocol, parseOTLPHeaders(headers), false)
		if err != nil {
			slog.Error("tenant trace route is not usable; its spans are dropped", "tenant_id", id, "err", redact.Text(err.Error()))
			r.broken[id] = true
			continue
		}
		r.tenants[id] = newDestination(exporter)
	}
	return r
}

func (r *router) OnStart(context.Context, sdktrace.ReadWriteSpan) {}

func (r *router) OnEnd(span sdktrace.ReadOnlySpan) {
	sampled := span.SpanContext().IsSampled()
	if !r.keep {
		if sampled {
			r.send(span)
		}
		return
	}
	id := span.SpanContext().TraceID()
	r.mu.Lock()
	if span.Status().Code == codes.Error && !r.failed[id] {
		r.failed[id] = true
		r.failures = append(r.failures, id)
		if len(r.failures) > maxErrorTraces {
			delete(r.failed, r.failures[0])
			r.failures = r.failures[1:]
		}
	}
	var release []sdktrace.ReadOnlySpan
	if r.failed[id] {
		release = r.takeLocked(id)
	}
	if sampled || r.failed[id] {
		release = append(release, span)
	} else {
		r.holdLocked(id, span)
	}
	r.mu.Unlock()
	for _, item := range release {
		r.send(item)
	}
}

func (r *router) takeLocked(id trace.TraceID) []sdktrace.ReadOnlySpan {
	spans := r.held[id]
	if spans == nil {
		return nil
	}
	delete(r.held, id)
	r.heldSize -= len(spans)
	for i, other := range r.order {
		if other == id {
			r.order = append(r.order[:i:i], r.order[i+1:]...)
			break
		}
	}
	return spans
}

func (r *router) holdLocked(id trace.TraceID, span sdktrace.ReadOnlySpan) {
	if len(r.held[id]) >= maxHeldPerTrace {
		return
	}
	if r.held[id] == nil {
		r.order = append(r.order, id)
	}
	r.held[id] = append(r.held[id], span)
	r.heldSize++
	for r.heldSize > maxHeldSpans && len(r.order) > 1 {
		r.takeLocked(r.order[0])
	}
}

func (r *router) send(span sdktrace.ReadOnlySpan) {
	tenant, domain := "", ""
	for _, kv := range span.Attributes() {
		switch string(kv.Key) {
		case attrTenant:
			tenant = kv.Value.AsString()
		case attrDomain:
			domain = kv.Value.AsString()
		}
	}
	if r.closed || r.broken[tenant] {
		countDropped(1, dropRoute)
		return
	}
	target := r.tenants[tenant]
	if target == nil {
		target = r.shared
	}
	if target == nil {
		countDropped(1, dropRoute)
		return
	}
	target.OnEnd(newSafeSpan(span, r.resourceFor(span.Resource(), tenant, domain)))
}

// resourceFor adds the tenant and domain to the resource. Spans are grouped by
// resource on the wire, so a collector can route on it.
func (r *router) resourceFor(base *resource.Resource, tenant, domain string) *resource.Resource {
	if tenant == "" && domain == "" {
		return base
	}
	key := [2]string{tenant, domain}
	r.resMu.Lock()
	defer r.resMu.Unlock()
	if got := r.resources[key]; got != nil {
		return got
	}
	var attrs []attribute.KeyValue
	if tenant != "" {
		attrs = append(attrs, attribute.String(attrTenant, scrubText(tenant)))
	}
	if domain != "" {
		attrs = append(attrs, attribute.String(attrDomain, scrubText(domain)))
	}
	merged, err := resource.Merge(base, resource.NewSchemaless(attrs...))
	if err != nil {
		return base
	}
	if len(r.resources) >= maxResources {
		clear(r.resources)
	}
	r.resources[key] = merged
	return merged
}

func (r *router) each(fn func(*destination) error) error {
	var first error
	var mu sync.Mutex
	var wg sync.WaitGroup
	run := func(d *destination) {
		wg.Go(func() {
			if err := fn(d); err != nil {
				mu.Lock()
				if first == nil {
					first = err
				}
				mu.Unlock()
			}
		})
	}
	if r.shared != nil {
		run(r.shared)
	}
	for _, d := range r.tenants {
		run(d)
	}
	wg.Wait()
	return first
}

func (r *router) ForceFlush(ctx context.Context) error {
	return r.each(func(d *destination) error { return d.ForceFlush(ctx) })
}

func (r *router) Shutdown(ctx context.Context) error {
	return r.each(func(d *destination) error { return d.Shutdown(ctx) })
}
