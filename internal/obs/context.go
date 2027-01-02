package obs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
)

// Attribute names shared by every span, baggage and the resource.
// defaultTenant names the tenant of a single-tenant install on spans.
const defaultTenant = "default"

const (
	attrRequestID = "request_id"
	attrCaseID    = "case_id"
	attrWorkID    = "work_id"
	attrTenant    = "tenant_id"
	attrDomain    = "domain_id"
)

type ctxKey int

const (
	requestIDKey ctxKey = iota + 1
	caseIDKey
	workIDKey
	claimAtKey
	spanKey
	tenantKey
	domainKey
	noContentKey
)

// NewID returns a 16-byte hex identifier.
func NewID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return hex.EncodeToString([]byte("agent-factory-id"))
	}
	return hex.EncodeToString(buf[:])
}

func WithRequestID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey, id)
}

func RequestID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

func WithCaseID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, caseIDKey, id)
}

func CaseID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(caseIDKey).(string)
	return id
}

func WithWorkID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, workIDKey, id)
}

func WorkID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(workIDKey).(string)
	return id
}

func WithWork(ctx context.Context, workID, caseID string) context.Context {
	ctx = WithWorkID(ctx, workID)
	return WithCaseID(ctx, caseID)
}

// WithTenant records the tenant that the work belongs to. Spans carry it, and it
// decides where they are exported.
func WithTenant(ctx context.Context, id string) context.Context {
	if id == "" {
		id = defaultTenant
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, tenantKey, strings.TrimSpace(id))
}

// Tenant returns the tenant in ctx, or the one the process is pinned to.
func Tenant(ctx context.Context) string {
	if ctx != nil {
		if id, ok := ctx.Value(tenantKey).(string); ok {
			return id
		}
	}
	return processTenant()
}

// WithDomain records the domain that the work belongs to.
func WithDomain(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, domainKey, id)
}

// Domain returns the domain in ctx.
func Domain(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(domainKey).(string)
	return id
}

// WithoutContent forbids prompt, reply and tool content on spans under ctx,
// whatever the settings say. Held-out and graded work uses it.
func WithoutContent(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, noContentKey, true)
}

func contentForbidden(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	off, _ := ctx.Value(noContentKey).(bool)
	return off
}
