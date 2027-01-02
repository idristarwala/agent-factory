package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

const maxSourceBody = 1 << 20

func (d *Declarative) lookupHTTP(spec Spec, req Request) Lookup {
	provenance := "evidence_source:" + spec.Name
	rendered := RenderURL(spec.URL, req)
	parsed, err := url.Parse(rendered)
	if err != nil {
		return failedLookup(spec.Name, provenance)
	}
	if err := d.policy().ValidateURL(parsed); err != nil {
		return failedLookup(spec.Name, provenance)
	}
	timeout := 15 * time.Second
	if spec.TimeoutSeconds > 0 {
		timeout = time.Duration(spec.TimeoutSeconds * float64(time.Second))
	}
	ctx, cancel := context.WithTimeout(req.context(), timeout)
	defer cancel()

	var body io.Reader
	if spec.Kind == KindGraphQL {
		if ContainsTemplate(spec.Query) {
			return failedLookup(spec.Name, provenance)
		}
		payload := map[string]any{"query": spec.Query, "variables": RenderMap(spec.Variables, req)}
		raw, err := json.Marshal(payload)
		if err != nil {
			return failedLookup(spec.Name, provenance)
		}
		body = bytes.NewReader(raw)
	}
	httpReq, err := http.NewRequestWithContext(ctx, spec.Method, parsed.String(), body)
	if err != nil {
		return failedLookup(spec.Name, provenance)
	}
	obs.InjectRequest(httpReq)
	if spec.Kind == KindGraphQL {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	for k, v := range ExpandHeaders(spec.Headers, req) {
		httpReq.Header.Set(k, v)
	}
	resp, err := d.client(timeout).Do(httpReq)
	if err != nil {
		return failedLookup(spec.Name, provenance)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSourceBody+1))
	if err != nil {
		return failedLookup(spec.Name, provenance)
	}
	if len(raw) > maxSourceBody {
		return failedLookup(spec.Name, provenance)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return absentLookup(spec.Name, provenance)
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return failedLookup(spec.Name, provenance)
	}
	var doc any
	if len(bytes.TrimSpace(raw)) == 0 {
		return failedLookup(spec.Name, provenance)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return failedLookup(spec.Name, provenance)
	}
	if spec.Kind == KindGraphQL {
		if m, ok := doc.(map[string]any); ok {
			if errs, ok := m["errors"]; ok && errs != nil {
				if list, ok := errs.([]any); !ok || len(list) > 0 {
					return failedLookup(spec.Name, provenance)
				}
			}
		}
	}
	value, ok := ExtractJSONPath(doc, spec.JSONPath)
	if !ok {
		return failedLookup(spec.Name, provenance)
	}
	if value == nil {
		return absentLookup(spec.Name, provenance)
	}
	if !matchesSchema(value, spec.Schema) {
		return failedLookup(spec.Name, provenance)
	}
	return Lookup{
		Name: spec.Name, Status: model.EvidencePresent, Value: value,
		Source: provenance, Provenance: provenance, Sensitivity: model.SensitivityInternal,
	}
}

func (d *Declarative) policy() egress.Policy {
	if d != nil && (len(d.Policy.AllowHosts) > 0 || d.Policy.AllowPrivate) {
		return d.Policy
	}
	return egress.FromEnv()
}

func (d *Declarative) client(timeout time.Duration) *http.Client {
	if d != nil && d.HTTP != nil {
		return d.HTTP
	}
	return d.policy().Client(timeout)
}

func cacheKey(spec Spec, req Request) string {
	return strings.Join([]string{spec.Name, req.CaseID, RenderURL(spec.URL, req), spec.Query, spec.Cursor, fmt.Sprint(spec.PageSize), fmt.Sprint(spec.MaxRows), fmt.Sprint(req.Input)}, "|")
}
