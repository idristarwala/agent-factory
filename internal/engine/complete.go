package engine

import (
	"context"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func (f *Factory) SetTokenSink(caseID string, sink providers.TokenHandler) {
	f.tokenMu.Lock()
	defer f.tokenMu.Unlock()
	if f.tokenSinks == nil {
		f.tokenSinks = map[string]providers.TokenHandler{}
	}
	if sink == nil {
		delete(f.tokenSinks, caseID)
		return
	}
	f.tokenSinks[caseID] = sink
}

func (f *Factory) tokenSink(caseID string) providers.TokenHandler {
	f.tokenMu.Lock()
	defer f.tokenMu.Unlock()
	if f.tokenSinks == nil {
		return nil
	}
	return f.tokenSinks[caseID]
}

func (f *Factory) publishToken(caseID, delta string) {
	if caseID == "" || delta == "" {
		return
	}
	safe := f.redactTokenDelta(caseID, delta, false)
	if safe == "" {
		return
	}
	if sink := f.tokenSink(caseID); sink != nil {
		sink(safe)
	}
	f.appendStreamJSON(StreamCaseID(caseID), map[string]any{
		"kind": "token", "case_id": caseID, "delta": safe, "at": f.Clock.NowISO(),
	})
}

func (f *Factory) flushTokenRedactor(caseID string) {
	safe := f.redactTokenDelta(caseID, "", true)
	if safe == "" {
		return
	}
	if sink := f.tokenSink(caseID); sink != nil {
		sink(safe)
	}
	f.appendStreamJSON(StreamCaseID(caseID), map[string]any{
		"kind": "token", "case_id": caseID, "delta": safe, "at": f.Clock.NowISO(),
	})
}

func (f *Factory) redactTokenDelta(caseID, delta string, flush bool) string {
	if f.redactMu == nil {
		f.redactMu = &sync.Mutex{}
	}
	f.redactMu.Lock()
	defer f.redactMu.Unlock()
	if f.tokenRedactors == nil {
		f.tokenRedactors = map[string]*redact.StreamRedactor{}
	}
	r := f.tokenRedactors[caseID]
	if r == nil {
		r = redact.NewStreamRedactor()
		f.tokenRedactors[caseID] = r
	}
	var out string
	if flush {
		out = r.Flush()
		delete(f.tokenRedactors, caseID)
		return out
	}
	return r.Write(delta)
}

func (f *Factory) chainedProvider(d model.Domain, primary providers.Provider) providers.Provider {
	hops := []providers.Provider{}
	if primary != nil {
		hops = append(hops, primary)
	}
	for _, hop := range d.FallbackChain {
		if p := providers.NamedFallback(hop.Provider, hop.Model, hop.BaseURL, ""); p != nil {
			hops = append(hops, f.build.charge(p, teamCalls))
		}
	}
	if chained := providers.FallbackChainFromEnv(nil); chained != nil {
		if chain, ok := chained.(*providers.Chain); ok {
			for _, hop := range chain.Providers {
				hops = append(hops, f.build.charge(hop, teamCalls))
			}
		} else {
			hops = append(hops, f.build.charge(chained, teamCalls))
		}
	}
	if f.Fallback != nil {
		hops = append(hops, f.build.charge(f.Fallback, teamCalls))
	}
	if len(hops) <= 1 {
		if len(hops) == 1 {
			return hops[0]
		}
		return primary
	}
	return &providers.Chain{Providers: hops}
}

func (f *Factory) completeProvider(ctx context.Context, d model.Domain, caseID string, provider providers.Provider, req providers.Request) (providers.Response, error) {
	if ctx == nil {
		ctx = f.callContext(caseID)
	} else if caseID != "" {
		ctx = obs.WithCaseID(ctx, caseID)
	}
	role := "worker"
	modelID := ""
	if namer, ok := provider.(interface{ Model() string }); ok {
		modelID = namer.Model()
	}
	ctx = providers.WithCacheIdentity(ctx, providers.CacheIdentity{RunID: caseID, Role: role, Model: modelID})
	chained := f.chainedProvider(d, provider)
	if sink := f.tokenSink(caseID); sink != nil {
		return providers.CompleteStreaming(ctx, chained, req, func(delta string) {
			f.publishToken(caseID, delta)
		})
	}
	return chained.Complete(ctx, req)
}
