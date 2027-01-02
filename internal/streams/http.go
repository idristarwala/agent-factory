package streams

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

// HTTP is an optional Durable Streams client for a standalone server or Electric Cloud.
type HTTP struct {
	BaseURL string
	APIKey  string
	Client  *http.Client
	tenant  string
}

func NewHTTP(baseURL, apiKey string) *HTTP {
	return &HTTP{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		Client:  &http.Client{Timeout: 90 * time.Second},
	}
}

// FromEnv returns a remote adapter when AGENT_FACTORY_DURABLE_STREAMS_URL is set.
func FromEnv() *HTTP {
	base := strings.TrimSpace(os.Getenv("AGENT_FACTORY_DURABLE_STREAMS_URL"))
	if base == "" {
		return nil
	}
	return NewHTTP(base, os.Getenv("AGENT_FACTORY_DURABLE_STREAMS_KEY"))
}

// maxRemoteBody bounds one page read from a remote stream server.
const maxRemoteBody = 32 << 20

// remoteTenantPrefix holds every stream that belongs to a named tenant.
const remoteTenantPrefix = "tenants/"

// For returns a view that keeps its streams under tenant on the shared server.
// The default tenant keeps the plain stream ids.
func (h *HTTP) For(tenant string) *HTTP {
	if h == nil {
		return nil
	}
	clone := *h
	clone.tenant = tenant
	return &clone
}

// streamURL maps a stream id to its address. The tenant is encoded, so no tenant
// name can spell another tenant's path. Ids that could climb out are refused.
func (h *HTTP) streamURL(id string) (string, error) {
	id = strings.TrimPrefix(id, "/")
	if h.tenant == "" && strings.HasPrefix(id, remoteTenantPrefix) {
		return "", fmt.Errorf("reserved stream id %q", id)
	}
	parts := strings.Split(id, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("invalid stream id %q", id)
		}
		parts[i] = url.PathEscape(part)
	}
	prefix := ""
	if h.tenant != "" {
		prefix = remoteTenantPrefix + base64.RawURLEncoding.EncodeToString([]byte(h.tenant)) + "/"
	}
	return h.BaseURL + "/" + prefix + strings.Join(parts, "/"), nil
}

func readRemoteBody(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxRemoteBody+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxRemoteBody {
		return nil, fmt.Errorf("stream response exceeded %d bytes", maxRemoteBody)
	}
	return raw, nil
}

func (h *HTTP) do(ctx context.Context, method, rawURL string, body []byte, headers map[string]string) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, err
	}
	obs.InjectRequestBaggage(req)
	if h.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+h.APIKey)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return h.Client.Do(req)
}

func (h *HTTP) Create(ctx context.Context, id, contentType string, closed bool, body []byte) (model.DurableStream, bool, error) {
	if contentType == "" {
		contentType = DefaultContentType
	}
	if err := store.RefuseSealed(id, body); err != nil {
		return model.DurableStream{}, false, err
	}
	headers := map[string]string{"Content-Type": contentType}
	if closed {
		headers["Stream-Closed"] = "true"
	}
	target, err := h.streamURL(id)
	if err != nil {
		return model.DurableStream{}, false, err
	}
	resp, err := h.do(ctx, http.MethodPut, target, body, headers)
	if err != nil {
		return model.DurableStream{}, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return model.DurableStream{}, false, fmt.Errorf("create stream: %s", resp.Status)
	}
	return model.DurableStream{ID: id, ContentType: contentType, Closed: closed, TailOffset: resp.Header.Get("Stream-Next-Offset")}, resp.StatusCode == http.StatusCreated, nil
}

func (h *HTTP) Ensure(ctx context.Context, id, contentType string) (model.DurableStream, error) {
	rec, _, err := h.Create(ctx, id, contentType, false, nil)
	return rec, err
}

func (h *HTTP) Head(ctx context.Context, id string) (model.DurableStream, error) {
	target, err := h.streamURL(id)
	if err != nil {
		return model.DurableStream{}, err
	}
	resp, err := h.do(ctx, http.MethodHead, target, nil, nil)
	if err != nil {
		return model.DurableStream{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return model.DurableStream{}, fmt.Errorf("stream not found")
	}
	if resp.StatusCode >= 300 {
		return model.DurableStream{}, fmt.Errorf("head stream: %s", resp.Status)
	}
	return model.DurableStream{
		ID: id, ContentType: resp.Header.Get("Content-Type"),
		Closed:     strings.EqualFold(resp.Header.Get("Stream-Closed"), "true"),
		TailOffset: resp.Header.Get("Stream-Next-Offset"),
	}, nil
}

func (h *HTTP) Append(ctx context.Context, id string, body []byte, opts model.StreamAppend) (model.StreamAppendResult, error) {
	if err := store.RefuseSealed(id, body); err != nil {
		return model.StreamAppendResult{}, err
	}
	headers := map[string]string{"Content-Type": DefaultContentType}
	if opts.Close {
		headers["Stream-Closed"] = "true"
	}
	if opts.HasProducer {
		headers["Producer-Id"] = opts.ProducerID
		headers["Producer-Epoch"] = fmt.Sprintf("%d", opts.Epoch)
		headers["Producer-Seq"] = fmt.Sprintf("%d", opts.Seq)
	}
	target, err := h.streamURL(id)
	if err != nil {
		return model.StreamAppendResult{}, err
	}
	resp, err := h.do(ctx, http.MethodPost, target, body, headers)
	if err != nil {
		return model.StreamAppendResult{}, err
	}
	defer resp.Body.Close()
	result := model.StreamAppendResult{
		NextOffset: resp.Header.Get("Stream-Next-Offset"),
		Closed:     strings.EqualFold(resp.Header.Get("Stream-Closed"), "true"),
		Duplicate:  resp.StatusCode == http.StatusNoContent,
	}
	if resp.StatusCode == http.StatusForbidden {
		result.StaleEpoch = true
		return result, fmt.Errorf("stale producer epoch")
	}
	if resp.StatusCode == http.StatusConflict {
		result.SeqGap = true
		return result, fmt.Errorf("producer sequence gap")
	}
	if resp.StatusCode >= 300 {
		return result, fmt.Errorf("append stream: %s", resp.Status)
	}
	return result, nil
}

func (h *HTTP) Read(ctx context.Context, id, offset string, _ int) (ReadResult, error) {
	u, err := h.streamURL(id)
	if err != nil {
		return ReadResult{}, err
	}
	if offset != "" {
		u += "?offset=" + url.QueryEscape(offset)
	}
	resp, err := h.do(ctx, http.MethodGet, u, nil, nil)
	if err != nil {
		return ReadResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return ReadResult{}, fmt.Errorf("read stream: %s", resp.Status)
	}
	raw, err := readRemoteBody(resp.Body)
	if err != nil {
		return ReadResult{}, fmt.Errorf("read stream: %w", err)
	}
	return decodeRemoteRead(id, resp, raw), nil
}

func (h *HTTP) Wait(ctx context.Context, id, offset string, timeout time.Duration) (ReadResult, error) {
	u, err := h.streamURL(id)
	if err != nil {
		return ReadResult{}, err
	}
	u += "?live=long-poll"
	if offset != "" {
		u += "&offset=" + url.QueryEscape(offset)
	}
	client := h.Client
	if timeout > 0 {
		clone := *h.Client
		clone.Timeout = timeout + 5*time.Second
		client = &clone
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ReadResult{}, err
	}
	obs.InjectRequestBaggage(req)
	if h.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+h.APIKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return ReadResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return ReadResult{}, fmt.Errorf("wait for stream: %s", resp.Status)
	}
	raw, err := readRemoteBody(resp.Body)
	if err != nil {
		return ReadResult{}, fmt.Errorf("wait for stream: %w", err)
	}
	return decodeRemoteRead(id, resp, raw), nil
}

func (h *HTTP) CloseStream(ctx context.Context, id string) error {
	_, err := h.Append(ctx, id, nil, model.StreamAppend{Close: true})
	return err
}

func (h *HTTP) Subscribe(string) (<-chan struct{}, func()) {
	ch := make(chan struct{})
	return ch, func() { close(ch) }
}

func decodeRemoteRead(id string, resp *http.Response, raw []byte) ReadResult {
	out := ReadResult{
		Stream: model.DurableStream{
			ID: id, ContentType: resp.Header.Get("Content-Type"),
			Closed:     strings.EqualFold(resp.Header.Get("Stream-Closed"), "true"),
			TailOffset: resp.Header.Get("Stream-Next-Offset"),
		},
		Body: raw, NextOffset: resp.Header.Get("Stream-Next-Offset"),
		UpToDate: strings.EqualFold(resp.Header.Get("Stream-Up-To-Date"), "true"),
		Closed:   strings.EqualFold(resp.Header.Get("Stream-Closed"), "true"),
		Cursor:   resp.Header.Get("Stream-Cursor"),
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) == nil {
		for i, item := range items {
			out.Messages = append(out.Messages, model.StreamMessage{StreamID: id, Seq: int64(i + 1), Body: string(item)})
		}
	}
	return out
}
