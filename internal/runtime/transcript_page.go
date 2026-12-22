package runtime

import (
	"context"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

// GetTranscriptPage is the bounded transcript read surface. It reuses the
// signed read authorization of observed sessions and never returns the whole
// native session to callers.
func (n *Node) GetTranscriptPage(ctx context.Context, rr domain.ReadRequest, adapterName, nativeSessionID, direction, cursor string, limit int) (adapter.TranscriptPage, error) {
	if adapterName == "" || nativeSessionID == "" {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeInvalidReadRequest)
	}
	targetID := adapterName + ":" + nativeSessionID
	if rr.TargetID != targetID {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeInvalidReadRequest)
	}
	if err := n.authorizeRead(ctx, rr, domain.RequestKindTranscriptPage, targetID); err != nil {
		return adapter.TranscriptPage{}, err
	}
	if adapterName == adapter.NameFake {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeUnsupportedCapability)
	}
	ad := n.adapterByName(adapterName)
	if ad == nil {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeUnsupportedCapability)
	}
	src, ok := ad.(adapter.TranscriptPageSource)
	if !ok {
		return adapter.TranscriptPage{}, domain.Err(domain.CodeUnsupportedCapability)
	}
	octx, cancel := context.WithTimeout(ctx, observeAdapterTimeout)
	defer cancel()
	page, err := src.ReadTranscriptPage(octx, adapter.TranscriptPageRequest{
		NativeSessionID: nativeSessionID, Direction: direction, Cursor: cursor, Limit: limit,
	})
	if err != nil || octx.Err() != nil {
		if err != nil {
			if de, ok := domain.AsError(err); ok {
				switch de.Code {
				case domain.CodeNotFound:
					return adapter.TranscriptPage{}, domain.Err(domain.CodeNotFound)
				case domain.CodeInvalidPayload:
					return adapter.TranscriptPage{}, domain.Err(domain.CodeInvalidReadRequest)
				}
			}
		}
		return adapter.TranscriptPage{}, domain.Err(domain.CodeAgentUnavailable)
	}
	return page, nil
}
