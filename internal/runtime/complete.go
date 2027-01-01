package runtime

import (
	"context"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func (r *Runner) SetTokenSink(caseID string, sink providers.TokenHandler) {
	r.tokenMu.Lock()
	defer r.tokenMu.Unlock()
	if r.tokenSinks == nil {
		r.tokenSinks = map[string]providers.TokenHandler{}
	}
	if sink == nil {
		delete(r.tokenSinks, caseID)
		return
	}
	r.tokenSinks[caseID] = sink
}

func (r *Runner) TokenSink(caseID string) providers.TokenHandler {
	r.tokenMu.Lock()
	defer r.tokenMu.Unlock()
	if r.tokenSinks == nil {
		return nil
	}
	return r.tokenSinks[caseID]
}

func (r *Runner) PublishToken(caseID, delta string) {
	if caseID == "" || delta == "" {
		return
	}
	safe := r.RedactTokenDelta(caseID, delta, false)
	if safe == "" {
		return
	}
	if sink := r.TokenSink(caseID); sink != nil {
		sink(safe)
	}
	r.host.AppendStreamJSON(StreamCaseID(caseID), map[string]any{
		"kind": "token", "case_id": caseID, "delta": safe, "at": r.host.Clock().NowISO(),
	})
}

func (r *Runner) FlushTokenRedactor(caseID string) {
	safe := r.RedactTokenDelta(caseID, "", true)
	if safe == "" {
		return
	}
	if sink := r.TokenSink(caseID); sink != nil {
		sink(safe)
	}
	r.host.AppendStreamJSON(StreamCaseID(caseID), map[string]any{
		"kind": "token", "case_id": caseID, "delta": safe, "at": r.host.Clock().NowISO(),
	})
}

func (r *Runner) RedactTokenDelta(caseID, delta string, flush bool) string {
	if r.redactMu == nil {
		r.redactMu = &sync.Mutex{}
	}
	r.redactMu.Lock()
	defer r.redactMu.Unlock()
	if r.tokenRedactors == nil {
		r.tokenRedactors = map[string]*redact.StreamRedactor{}
	}
	redactor := r.tokenRedactors[caseID]
	if redactor == nil {
		redactor = redact.NewStreamRedactor()
		r.tokenRedactors[caseID] = redactor
	}
	var out string
	if flush {
		out = redactor.Flush()
		delete(r.tokenRedactors, caseID)
		return out
	}
	return redactor.Write(delta)
}

func (r *Runner) ChainedProvider(d model.Domain, primary providers.Provider) providers.Provider {
	hops := []providers.Provider{}
	if primary != nil {
		hops = append(hops, primary)
	}
	for _, hop := range d.FallbackChain {
		if p := providers.NamedFallback(hop.Provider, hop.Model, hop.BaseURL, ""); p != nil {
			hops = append(hops, r.host.ChargeTeam(p))
		}
	}
	if chained := providers.FallbackChainFromEnv(nil); chained != nil {
		if chain, ok := chained.(*providers.Chain); ok {
			for _, hop := range chain.Providers {
				hops = append(hops, r.host.ChargeTeam(hop))
			}
		} else {
			hops = append(hops, r.host.ChargeTeam(chained))
		}
	}
	if r.host.FallbackProvider() != nil {
		hops = append(hops, r.host.ChargeTeam(r.host.FallbackProvider()))
	}
	if len(hops) <= 1 {
		if len(hops) == 1 {
			return hops[0]
		}
		return primary
	}
	return &providers.Chain{Providers: hops}
}

func (r *Runner) CompleteProvider(ctx context.Context, d model.Domain, caseID string, provider providers.Provider, req providers.Request) (providers.Response, error) {
	if ctx == nil {
		ctx = r.host.CallContext(caseID)
	} else if caseID != "" {
		ctx = obs.WithCaseID(ctx, caseID)
	}
	role := "worker"
	modelID := ""
	if namer, ok := provider.(interface{ Model() string }); ok {
		modelID = namer.Model()
	}
	ctx = providers.WithCacheIdentity(ctx, providers.CacheIdentity{RunID: caseID, Role: role, Model: modelID})
	chained := r.ChainedProvider(d, provider)
	if sink := r.TokenSink(caseID); sink != nil {
		return providers.CompleteStreaming(ctx, chained, req, func(delta string) {
			r.PublishToken(caseID, delta)
		})
	}
	return chained.Complete(ctx, req)
}
