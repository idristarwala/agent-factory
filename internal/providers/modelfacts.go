package providers

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

const (
	CapTools      = "tools"
	CapImages     = "images"
	CapStream     = "stream"
	CapSystem     = "system"
	CapStructured = "structured"
	CapContext    = "context_window"
	CapParam      = "unsupported_param"
	CapCacheKey   = "prompt_cache_key"
)

// ModelFact is one learned capability constraint for a provider/model pair.
type ModelFact struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Capability    string `json:"capability"`
	Detail        string `json:"detail,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
}

// ModelFacts is a process-wide capability cache keyed by provider + model.
type ModelFacts struct {
	mu    sync.RWMutex
	facts map[string]ModelFact
	seen  map[string]bool
}

var defaultFacts = NewModelFacts()

// DefaultModelFacts returns the process capability cache.
func DefaultModelFacts() *ModelFacts { return defaultFacts }

// NewModelFacts builds an empty cache.
func NewModelFacts() *ModelFacts {
	return &ModelFacts{facts: map[string]ModelFact{}, seen: map[string]bool{}}
}

func factKey(provider, model, capability string) string {
	return strings.ToLower(strings.TrimSpace(provider)) + "\x00" + strings.ToLower(strings.TrimSpace(model)) + "\x00" + capability
}

// Record stores a learned constraint. The second return is true the first time
// this (provider, model, capability) is recorded.
func (f *ModelFacts) Record(fact ModelFact) bool {
	if f == nil {
		f = defaultFacts
	}
	key := factKey(fact.Provider, fact.Model, fact.Capability)
	f.mu.Lock()
	defer f.mu.Unlock()
	_, existed := f.facts[key]
	f.facts[key] = fact
	if existed || f.seen[key] {
		return false
	}
	f.seen[key] = true
	return true
}

// Has reports whether a capability constraint is already known.
func (f *ModelFacts) Has(provider, model, capability string) bool {
	if f == nil {
		f = defaultFacts
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	_, ok := f.facts[factKey(provider, model, capability)]
	return ok
}

// Get returns a stored fact.
func (f *ModelFacts) Get(provider, model, capability string) (ModelFact, bool) {
	if f == nil {
		f = defaultFacts
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	fact, ok := f.facts[factKey(provider, model, capability)]
	return fact, ok
}

// List returns every learned fact.
func (f *ModelFacts) List() []ModelFact {
	if f == nil {
		f = defaultFacts
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]ModelFact, 0, len(f.facts))
	for _, fact := range f.facts {
		out = append(out, fact)
	}
	return out
}

var (
	toolsRefuse      = regexp.MustCompile(`(?i)(does not support|unsupported|unknown|not enabled).{0,40}(tool|function.?call)|tools? (are|is) not supported`)
	imagesRefuse     = regexp.MustCompile(`(?i)(does not support|unsupported|invalid).{0,40}(image|vision|multimodal)|image(_url)? (input|content) (is )?not supported`)
	streamRefuse     = regexp.MustCompile(`(?i)(does not support|unsupported).{0,30}stream|streaming is not supported`)
	systemRefuse     = regexp.MustCompile(`(?i)(does not support|unsupported|unknown).{0,40}system|system (role|messages?) .{0,20}not (allowed|supported)`)
	structuredRefuse = regexp.MustCompile(`(?i)(response_format|json_schema|json_object|responseSchema|output_config).{0,40}(not supported|unsupported|unknown|invalid)|does not support.{0,30}(structured|json schema)`)
	contextRefuse    = regexp.MustCompile(`(?i)(context (length|window)|maximum context|too many tokens|prompt is too long).{0,40}(\d{3,7})|(\d{3,7}).{0,20}(maximum|max) context`)
	paramRefuse      = regexp.MustCompile(`(?i)(unknown|unsupported|unexpected|unrecognized).{0,20}(parameter|field|property|argument)[:\s]+['"]?([A-Za-z0-9_.]+)`)
	cacheKeyRefuse   = regexp.MustCompile(`(?i)prompt_cache_key`)
)

// ClassifyRefusal maps a provider error onto a typed capability constraint.
// Unrecognized errors return an empty capability so callers can propagate them.
func ClassifyRefusal(err error) (capability, detail string, contextWindow int) {
	if err == nil {
		return "", "", 0
	}
	msg := err.Error()
	switch {
	case cacheKeyRefuse.MatchString(msg) && (strings.Contains(strings.ToLower(msg), "unknown") || strings.Contains(strings.ToLower(msg), "unsupported") || strings.Contains(strings.ToLower(msg), "unexpected")):
		return CapCacheKey, "prompt_cache_key", 0
	case toolsRefuse.MatchString(msg):
		return CapTools, msg, 0
	case imagesRefuse.MatchString(msg):
		return CapImages, msg, 0
	case streamRefuse.MatchString(msg):
		return CapStream, msg, 0
	case systemRefuse.MatchString(msg):
		return CapSystem, msg, 0
	case structuredRefuse.MatchString(msg):
		return CapStructured, msg, 0
	case contextRefuse.MatchString(msg):
		return CapContext, msg, parseContextWindow(msg)
	case paramRefuse.MatchString(msg):
		m := paramRefuse.FindStringSubmatch(msg)
		detail = msg
		if len(m) > 3 {
			detail = m[3]
		}
		return CapParam, detail, 0
	default:
		return "", "", 0
	}
}

func parseContextWindow(msg string) int {
	m := contextRefuse.FindStringSubmatch(msg)
	for _, part := range m {
		if n, err := strconv.Atoi(part); err == nil && n >= 256 {
			return n
		}
	}
	num := regexp.MustCompile(`\d{3,7}`)
	if found := num.FindString(msg); found != "" {
		if n, err := strconv.Atoi(found); err == nil && n >= 256 {
			return n
		}
	}
	return 0
}

// AdaptRequest strips the unsupported feature so the call can be retried once.
func AdaptRequest(req Request, capability string, contextWindow int) Request {
	switch capability {
	case CapTools:
		req.Tools = nil
	case CapImages:
		req.Images = nil
	case CapStructured:
		req.JSONSchema = nil
		req.JSONSchemaName = ""
	case CapSystem:
		req.Instructions = ""
	case CapContext:
		if contextWindow > 0 && (req.MaxTokens == 0 || req.MaxTokens > contextWindow/4) {
			req.MaxTokens = contextWindow / 4
			if req.MaxTokens < 16 {
				req.MaxTokens = 16
			}
		}
	case CapParam, CapCacheKey:
		// Caller drops the offending outbound field.
	}
	return req
}

// DropRefusedSampling removes temperature or seed after a model refuses the field.
func DropRefusedSampling(req Request, detail string) Request {
	switch strings.ToLower(strings.TrimSpace(detail)) {
	case "temperature":
		req.Temperature = nil
		req.TemperatureSet = false
	case "seed":
		req.Seed = 0
	}
	return req
}

// SamplingSupported reports whether this model is known to accept the sampling fields.
func SamplingSupported(model string, temperature, seed bool) bool {
	if temperature && (!samplingTemperatureOK("openai", model) || !samplingTemperatureOK("anthropic", model) || IsReasoningModel(model)) {
		return false
	}
	if seed && !samplingSeedOK("openai", model) {
		return false
	}
	return true
}

// ApplyKnownFacts mutates a request using already-learned constraints.
func ApplyKnownFacts(provider, model string, req Request) Request {
	facts := DefaultModelFacts()
	if facts.Has(provider, model, CapTools) {
		req.Tools = nil
	}
	if facts.Has(provider, model, CapImages) {
		req.Images = nil
	}
	if facts.Has(provider, model, CapStructured) {
		req.JSONSchema = nil
	}
	if facts.Has(provider, model, CapSystem) {
		req.Instructions = ""
	}
	if fact, ok := facts.Get(provider, model, CapContext); ok && fact.ContextWindow > 0 {
		req = AdaptRequest(req, CapContext, fact.ContextWindow)
	}
	return req
}
