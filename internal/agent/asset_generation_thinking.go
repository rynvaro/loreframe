package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// SupportsSVGThinkingControl limits the provider-specific setting to the
// official DeepSeek API and models that accept the thinking parameter.
func (r *Runtime) SupportsSVGThinkingControl() bool {
	u, err := url.Parse(r.cfg.BaseURL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "api.deepseek.com") {
		return false
	}
	switch r.cfg.ModelRef {
	case "deepseek-flash", "deepseek-v4-pro":
		return true
	default:
		return false
	}
}

// svgNonThinkingModel is scoped to an explicitly opted-out SVG attempt.
// The existing Creator and Player models and their transports are unchanged.
func (r *Runtime) svgNonThinkingModel() (*ContextModel, error) {
	if !r.SupportsSVGThinkingControl() {
		return nil, errors.New("SVG thinking control is not supported by the configured provider")
	}
	cfg := r.cfg
	client := cfg.HTTPClient
	if client == nil {
		client = defaultHTTPClient()
	}
	cloned := *client
	next := cloned.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	cloned.Transport = svgNonThinkingTransport{next: next}
	cfg.HTTPClient = &cloned
	inner, err := buildProviderModel(cfg, nil)
	if err != nil {
		return nil, err
	}
	provider := r.CreatorModel(nil)
	provider.Inner = inner
	return provider, nil
}

type svgNonThinkingTransport struct{ next http.RoundTripper }

func (t svgNonThinkingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL.Path, "/chat/completions") {
		return t.next.RoundTrip(req)
	}
	if req.Body == nil {
		return nil, errors.New("missing SVG provider request body")
	}
	data, err := io.ReadAll(io.LimitReader(req.Body, MaxSerializedRequestBytes+1))
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(data) > MaxSerializedRequestBytes {
		return nil, ErrRequestTooLarge
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(data, &body); err != nil || body == nil {
		return nil, errors.New("invalid SVG provider request")
	}
	body["thinking"] = json.RawMessage(`{"type":"disabled"}`)
	wire, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if len(wire) > MaxSerializedRequestBytes {
		return nil, ErrRequestTooLarge
	}
	out := req.Clone(req.Context())
	out.Body = io.NopCloser(bytes.NewReader(wire))
	out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(wire)), nil }
	out.ContentLength = int64(len(wire))
	return t.next.RoundTrip(out)
}
