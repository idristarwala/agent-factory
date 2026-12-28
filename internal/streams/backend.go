package streams

import (
	"context"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

const DefaultContentType = "application/json"

// ReadResult is one catch-up or live page of a durable stream.
type ReadResult struct {
	Stream     model.DurableStream
	Messages   []model.StreamMessage
	Body       []byte
	NextOffset string
	UpToDate   bool
	Closed     bool
	Cursor     string
}

// Backend is the Durable Streams storage or remote adapter.
type Backend interface {
	Create(ctx context.Context, id, contentType string, closed bool, body []byte) (model.DurableStream, bool, error)
	Ensure(ctx context.Context, id, contentType string) (model.DurableStream, error)
	Head(ctx context.Context, id string) (model.DurableStream, error)
	Append(ctx context.Context, id string, body []byte, opts model.StreamAppend) (model.StreamAppendResult, error)
	Read(ctx context.Context, id, offset string, limit int) (ReadResult, error)
	Wait(ctx context.Context, id, offset string, timeout time.Duration) (ReadResult, error)
	CloseStream(ctx context.Context, id string) error
	Subscribe(id string) (<-chan struct{}, func())
}
