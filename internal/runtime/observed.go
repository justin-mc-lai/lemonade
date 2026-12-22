package runtime

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	probeAdapterTimeout   = 8 * time.Second
	observeAdapterTimeout = 10 * time.Second
)

func restoreSupported(ad adapter.Adapter) bool {
	if ad == nil {
		return false
	}
	if _, ok := ad.(adapter.SessionRestorer); !ok {
		return false
	}
	return effectiveDriverCapabilities(ad, ad.Capabilities()).Supports(domain.CommandTypeSessionRestore)
}

func observedErrorCode(err error) string {
	if de, ok := domain.AsError(err); ok {
		switch de.Code {
		case domain.CodeAgentProtocolError:
			return domain.CodeAgentProtocolError
		case domain.CodeUnsupportedCapability:
			return domain.CodeUnsupportedCapability
		case domain.CodeNotFound:
			return domain.CodeNotFound
		case domain.CodeInvalidPayload:
			return domain.CodeInvalidPayload
		}
	}
	return domain.CodeAgentUnavailable
}

func (n *Node) ListAgents(ctx context.Context, rr domain.ReadRequest) ([]adapter.ProbeResult, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindListAgents, n.cfg.NodeID); err != nil {
		return nil, err
	}
	type entry struct {
		name string
		ad   adapter.AgentProber
	}
	var entries []entry
	for _, ad := range n.adapterList() {
		if p, ok := ad.(adapter.AgentProber); ok {
			entries = append(entries, entry{name: ad.Name(), ad: p})
		}
	}
	results := make([]adapter.ProbeResult, len(entries))
	var wg sync.WaitGroup
	for i, e := range entries {
		wg.Add(1)
		go func(i int, name string, prober adapter.AgentProber) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, probeAdapterTimeout)
			defer cancel()
			res, err := prober.Probe(pctx)
			if err != nil || pctx.Err() != nil {
				var caps []string
				if ad := n.adapterByName(name); ad != nil {
					caps = ad.Capabilities().List()
				}
				results[i] = adapter.ProbeResult{
					Agent: name, Status: adapter.ProbeStatusUnavailable,
					ReasonCode: adapter.ReasonProbeFailed, Capabilities: caps,
					ModelSelection: "cli_default",
				}
				return
			}
			if res.Agent == "" {
				res.Agent = name
			}
			if drv, ok := n.adapterByName(name).(adapter.Driver); ok {
				desc := drv.Descriptor()
				probeCaps := adapter.CapabilitiesFromList(res.Capabilities)
				resolved := adapter.ResolveCapabilities(desc, &probeCaps, nil)
				res.Capabilities = resolved.Effective.List()
				res.DriverID = desc.DriverID
				res.ControlMode = string(desc.ControlMode)
				res.Degraded = desc.Degraded
				res.Restrictions = append([]string(nil), desc.Restrictions...)
				res.CapabilitySources = resolved.Sources
			}
			results[i] = res
		}(i, e.name, e.ad)
	}
	wg.Wait()
	sort.SliceStable(results, func(i, j int) bool { return results[i].Agent < results[j].Agent })
	if results == nil {
		results = []adapter.ProbeResult{}
	}
	return results, nil
}

func (n *Node) ListObservedSessions(ctx context.Context, rr domain.ReadRequest, adapterFilter string) (*ObservedSessionList, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindListObserved, n.cfg.NodeID); err != nil {
		return nil, err
	}
	out := &ObservedSessionList{Sessions: []adapter.ObservedSession{}, Errors: []ObservedSourceError{}}
	type entry struct {
		name string
		ad   adapter.Adapter
		src  adapter.ObservedSessionSource
	}
	var entries []entry
	if adapterFilter != "" {
		if adapterFilter == adapter.NameFake {
			out.Errors = append(out.Errors, ObservedSourceError{Agent: adapterFilter, ReasonCode: domain.CodeUnsupportedCapability})
			return out, nil
		}
		ad := n.adapterByName(adapterFilter)
		if ad == nil {
			out.Errors = append(out.Errors, ObservedSourceError{Agent: adapterFilter, ReasonCode: domain.CodeUnsupportedCapability})
			return out, nil
		}
		src, ok := ad.(adapter.ObservedSessionSource)
		if !ok {
			out.Errors = append(out.Errors, ObservedSourceError{Agent: adapterFilter, ReasonCode: domain.CodeUnsupportedCapability})
			return out, nil
		}
		entries = append(entries, entry{name: adapterFilter, ad: ad, src: src})
	} else {
		for _, ad := range n.adapterList() {
			if src, ok := ad.(adapter.ObservedSessionSource); ok {
				entries = append(entries, entry{name: ad.Name(), ad: ad, src: src})
			}
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, e := range entries {
		wg.Add(1)
		go func(e entry) {
			defer wg.Done()
			octx, cancel := context.WithTimeout(ctx, observeAdapterTimeout)
			defer cancel()
			sessions, err := e.src.DiscoverObserved(octx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || octx.Err() != nil {
				code := domain.CodeAgentUnavailable
				if err != nil {
					code = observedErrorCode(err)
					if code == domain.CodeNotFound || code == domain.CodeInvalidPayload {
						code = domain.CodeAgentUnavailable
					}
				}
				out.Errors = append(out.Errors, ObservedSourceError{Agent: e.name, ReasonCode: code})
				return
			}
			restorable := restoreSupported(e.ad)
			for _, s := range sessions {
				if s.Adapter == "" {
					s.Adapter = e.name
				}
				s.ReadOnly = true
				s.Capabilities = []string{}
				applyObservedDriverMetadata(e.ad, &s)
				s.RestoreSupported = restorable
				if s.Cursor == "" {
					s.Cursor = s.Adapter + ":" + s.NativeSessionID + ":0"
				}
				if s.EventCount < 0 {
					s.EventCount = 0
				}
				out.Sessions = append(out.Sessions, s)
			}
		}(e)
	}
	wg.Wait()
	sort.SliceStable(out.Sessions, func(i, j int) bool {
		if out.Sessions[i].Adapter != out.Sessions[j].Adapter {
			return out.Sessions[i].Adapter < out.Sessions[j].Adapter
		}
		return out.Sessions[i].NativeSessionID < out.Sessions[j].NativeSessionID
	})
	sort.SliceStable(out.Errors, func(i, j int) bool { return out.Errors[i].Agent < out.Errors[j].Agent })
	return out, nil
}

func (n *Node) GetObservedSession(ctx context.Context, rr domain.ReadRequest, adapterName, nativeSessionID string) (*ObservedSessionDetail, error) {
	if adapterName == "" || nativeSessionID == "" {
		return nil, domain.Err(domain.CodeInvalidReadRequest)
	}
	targetID := adapterName + ":" + nativeSessionID
	if rr.TargetID != targetID {
		return nil, domain.Err(domain.CodeInvalidReadRequest)
	}
	if err := n.authorizeRead(ctx, rr, domain.RequestKindObservedSession, targetID); err != nil {
		return nil, err
	}
	if adapterName == adapter.NameFake {
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	ad := n.adapterByName(adapterName)
	if ad == nil {
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	src, ok := ad.(adapter.ObservedSessionSource)
	if !ok {
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	octx, cancel := context.WithTimeout(ctx, observeAdapterTimeout)
	defer cancel()
	detail, err := src.ReadObserved(octx, nativeSessionID)
	if err != nil || octx.Err() != nil {
		if err != nil {
			if de, ok := domain.AsError(err); ok {
				switch de.Code {
				case domain.CodeNotFound:
					return nil, domain.Err(domain.CodeNotFound)
				case domain.CodeUnsupportedCapability:
					return nil, domain.Err(domain.CodeUnsupportedCapability)
				case domain.CodeAgentProtocolError:
					return nil, domain.Err(domain.CodeAgentProtocolError)
				case domain.CodeInvalidPayload:
					return nil, domain.Err(domain.CodeInvalidReadRequest)
				}
			}
		}
		return nil, domain.Err(domain.CodeAgentUnavailable)
	}
	norm := adapter.NormalizeObservedSession(detail.ObservedSession, detail.Events)
	if norm.ObservedSession.Adapter == "" {
		norm.ObservedSession.Adapter = ad.Name()
	}
	if norm.ObservedSession.NativeSessionID == "" {
		norm.ObservedSession.NativeSessionID = nativeSessionID
	}
	norm.ObservedSession.RestoreSupported = restoreSupported(ad)
	applyObservedDriverMetadata(ad, &norm.ObservedSession)
	if norm.Events == nil {
		norm.Events = []adapter.ObservedEvent{}
	}
	return &ObservedSessionDetail{Session: norm.ObservedSession, Events: norm.Events}, nil
}

func applyObservedDriverMetadata(ad adapter.Adapter, s *adapter.ObservedSession) {
	if ad == nil || s == nil {
		return
	}
	drv, ok := ad.(adapter.Driver)
	if !ok {
		return
	}
	desc := drv.Descriptor()
	s.DriverID = desc.DriverID
	s.ControlMode = string(desc.ControlMode)
	s.Degraded = desc.Degraded
	s.Restrictions = append([]string(nil), desc.Restrictions...)
}
