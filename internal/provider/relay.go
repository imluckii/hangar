package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// NativeModelLister exposes the complete native envelope and response head.
// Models remains the catalog/routing view; it must not define the wire shape.
type NativeModelLister interface {
	ListModels(context.Context, Account, string, http.Header) (*Response, error)
}

// ModelScopeError uses a provider's observed model-access error for a local
// account-scope refusal, without sending inference outside the key's scope.
type ModelScopeError interface {
	ModelUnavailable(context.Context, Account, string) error
}

// CopyHeaders preserves end-to-end headers, including future vendor headers.
// The transport owns hop headers; connection-nominated fields cannot cross.
func CopyHeaders(dst, src http.Header) {
	blocked := map[string]bool{"connection": true, "proxy-connection": true, "keep-alive": true, "proxy-authenticate": true, "proxy-authorization": true, "te": true, "trailer": true, "transfer-encoding": true, "upgrade": true, "content-length": true}
	for _, value := range src.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			blocked[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	for name, values := range src {
		if !blocked[strings.ToLower(name)] {
			dst[name] = append([]string(nil), values...)
		}
	}
}

// CopyRequestHeaders excludes the gateway's credentials and private routing
// headers. Each provider supplies its own upstream identity after this copy.
func CopyRequestHeaders(dst, src http.Header) {
	copy := make(http.Header)
	CopyHeaders(copy, src)
	for name, values := range copy {
		lower := strings.ToLower(name)
		if lower == "authorization" || lower == "x-api-key" || lower == "cookie" || lower == "host" || lower == "accept-encoding" || lower == "chatgpt-account-id" || strings.HasPrefix(lower, "sec-websocket-") || strings.HasPrefix(lower, "x-hangar-") || strings.HasPrefix(lower, "x-forwarded-") {
			continue
		}
		dst[name] = values
	}
}

// HTTPResponse retains native bytes, status and headers, also for errors with
// empty or non-JSON bodies. Error bodies are bounded like inference replies.
func HTTPResponse(resp *http.Response) (*Response, error) {
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
		if err != nil {
			return nil, err
		}
		if len(body) > 8<<20 {
			return nil, fmt.Errorf("upstream error response exceeds 8 MB")
		}
		return nil, &StatusError{Code: resp.StatusCode, Body: string(body), Headers: resp.Header}
	}
	return &Response{Native: true, StatusCode: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Header: resp.Header, Body: resp.Body}, nil
}

// CatalogModels reads native entries without changing fields or order.
func CatalogModels(body []byte, field, idField string) ([]Model, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	raw, ok := envelope[field]
	if !ok {
		return nil, fmt.Errorf("native catalog has no %s array", field)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	out := make([]Model, 0, len(entries))
	for _, entry := range entries {
		var props map[string]json.RawMessage
		if err := json.Unmarshal(entry, &props); err != nil {
			return nil, err
		}
		var id string
		if err := json.Unmarshal(props[idField], &id); err != nil || id == "" {
			return nil, fmt.Errorf("invalid native model identifier")
		}
		out = append(out, Model{ID: id, Raw: entry})
	}
	return out, nil
}

// EditModelList replaces only the array value. Envelope fields, raw entries,
// whitespace outside the array, and HTML characters survive unchanged.
func EditModelList(body []byte, field string, edit func([]json.RawMessage) []json.RawMessage) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("invalid catalog envelope")
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, err
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return nil, err
		}
		if key != field {
			continue
		}
		var entries []json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, err
		}
		replacement := edit(entries)
		if len(replacement) == len(entries) {
			same := true
			for i := range entries {
				if !bytes.Equal(entries[i], replacement[i]) {
					same = false
					break
				}
			}
			if same {
				return body, nil
			}
		}
		end := int(d.InputOffset())
		start := end - len(raw)
		var out bytes.Buffer
		out.Write(body[:start])
		out.WriteByte('[')
		for i, entry := range replacement {
			if i > 0 {
				out.WriteByte(',')
			}
			out.Write(entry)
		}
		out.WriteByte(']')
		out.Write(body[end:])
		return out.Bytes(), nil
	}
	return nil, fmt.Errorf("native catalog has no %s array", field)
}
