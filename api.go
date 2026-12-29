package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type apiClient struct {
	base, key    string
	api, storage *http.Client
}

func httpClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func newClient(env, key string) *apiClient {
	host := "platform.higgsfield.ai"
	if env == "dev" {
		host = "dev-api.higgsfield.com"
	}
	base := url.URL{Scheme: "https", Host: host, Path: "/v1/models/magi-2"}
	storage := httpClient(30 * time.Minute)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	storage.Transport = transport
	return &apiClient{base: base.String(), key: key, api: httpClient(30 * time.Second), storage: storage}
}

func waitRetry(ctx context.Context, attempt int, header string) error {
	delay := time.Second << attempt
	if seconds, err := strconv.ParseInt(header, 10, 32); err == nil && seconds >= 0 {
		delay = time.Duration(seconds) * time.Second
	} else if deadline, err := http.ParseTime(header); err == nil {
		delay = time.Until(deadline)
	}
	if delay > time.Minute {
		return fail(7, "RETRY_LATER", "Server requested a longer pause. Retry later.")
	}
	var jitter [1]byte
	rand.Read(jitter[:])
	delay = max(0, delay) + time.Duration(jitter[0])*time.Millisecond
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}
func transient(status int) bool {
	return status == 408 || status == 429 || status >= 500 && status <= 599
}

func bounded(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, network()
	}
	if int64(len(data)) > limit {
		return nil, integrity("Response exceeds size limit.")
	}
	return data, nil
}
func apiOperation(request *http.Request) string {
	switch {
	case request.URL.Path == "/v1/models/magi-2":
		return "model card"
	case strings.Contains(request.URL.Path, "/tree/"):
		return "file list"
	case strings.Contains(request.URL.Path, "/resolve/"):
		return "file metadata"
	case strings.Contains(request.URL.Path, "/sign/"):
		return "range authorization"
	}
	return "model request"
}

func apiError(response *http.Response) error {
	code := response.Header.Get("X-Error-Code")
	if response.Request.Method != "HEAD" {
		var body struct {
			Code string `json:"code"`
		}
		if json.NewDecoder(io.LimitReader(response.Body, 16384)).Decode(&body) == nil {
			code = body.Code
		}
	}
	switch response.StatusCode {
	case 401:
		return fail(3, "UNAUTHENTICATED", "Check the API key and its expiration.")
	case 403:
		switch code {
		case "TOS_REQUIRED":
			return fail(4, code, "The API requires acceptance of the model terms before downloading.")
		case "api_key_disabled", "api_key_expired":
			return fail(3, "UNAUTHENTICATED", "API key disabled or expired.")
		}
		return fail(5, "ACCESS_DENIED", "The account or key lacks access to this operation.")
	case 404:
		return fail(6, "NOT_FOUND", "Model, revision or path unavailable.")
	case http.StatusRequestedRangeNotSatisfiable:
		return integrity("The API rejected the requested chunk. Check the pinned model revision.")
	case http.StatusMethodNotAllowed:
		return fail(8, "METHOD_NOT_ALLOWED", "The API does not support this "+apiOperation(response.Request)+" operation (HTTP 405). Check the CLI and API versions.")
	case http.StatusServiceUnavailable:
		return fail(7, "UNAVAILABLE", "The MAGI-2 API is unavailable for the "+apiOperation(response.Request)+" (HTTP 503). Retry later.")
	case http.StatusTooManyRequests:
		if code == "DAILY_BYTES_EXCEEDED" {
			return fail(7, code, "Daily account download allowance reached (HTTP 429). Retry after 00:00 UTC.")
		}
		return fail(7, "RATE_LIMITED", "The API rate limit was reached (HTTP 429). Retry later.")
	}
	if transient(response.StatusCode) {
		return fail(7, "API_ERROR", "The MAGI-2 API could not complete the "+apiOperation(response.Request)+" (HTTP "+strconv.Itoa(response.StatusCode)+"). Retry later.")
	}
	return integrity("Unexpected API response (" + strconv.Itoa(response.StatusCode) + ").")
}

func (c *apiClient) request(ctx context.Context, method, suffix string, body []byte, expected int, output any) (http.Header, error) {
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, method, c.base+suffix, bytes.NewReader(body))
		if err != nil {
			return nil, integrity("Invalid API endpoint.")
		}
		req.Header.Set("Authorization", "Key "+c.key)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		response, err := c.api.Do(req)
		if err == nil && response.StatusCode != expected {
			failure := apiError(response)
			response.Body.Close()
			if !transient(response.StatusCode) || attempt >= 3 || codeOf(failure) == "DAILY_BYTES_EXCEEDED" {
				return nil, failure
			}
			if err = waitRetry(ctx, attempt, response.Header.Get("Retry-After")); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil && (method == "GET" || method == "HEAD") && attempt < 3 {
			if err = waitRetry(ctx, attempt, ""); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, fail(7, "API_CONNECTION_FAILED", "Could not reach the MAGI-2 API. Check your connection and retry.")
		}
		defer response.Body.Close()
		if output != nil {
			data, err := bounded(response.Body, 8<<20)
			if err != nil {
				if codeOf(err) == "TRANSFER_FAILED" {
					return nil, fail(7, "API_CONNECTION_FAILED", "Could not read the MAGI-2 API response. Retry later.")
				}
				return nil, err
			}
			if json.Unmarshal(data, output) != nil {
				return nil, integrity("Malformed API response.")
			}
		}
		return response.Header, nil
	}
}

type card struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Count    int    `json:"file_count"`
	Bytes    int64  `json:"total_bytes"`
	Gated    bool   `json:"gated"`
}

func (c *apiClient) modelInfo(ctx context.Context, o options) (card, error) {
	if o.consumerGPU {
		m, err := c.tree(ctx, o, "")
		if err != nil {
			return card{}, err
		}
		return card{ID: consumerModel, Revision: m.Revision, Count: m.Count, Bytes: m.Bytes, Gated: true}, nil
	}
	var model card
	_, err := c.request(ctx, "GET", "", nil, 200, &model)
	if err == nil && (model.ID != "magi-2" || !exactRevision(model.Revision) || model.Count < 1 || model.Bytes <= 0) {
		err = integrity("Invalid model card.")
	}
	return model, err
}

func resolvePath(revision, name string) string {
	parts := strings.Split(name, "/")
	for index, part := range parts {
		parts[index] = url.PathEscape(part)
	}
	return "/resolve/" + url.PathEscape(revision) + "/" + strings.Join(parts, "/")
}

func (c *apiClient) diagnose(ctx context.Context, revision string, file entry) error {
	headers, err := c.request(ctx, "HEAD", resolvePath(revision, file.Path), nil, 200, nil)
	if err != nil {
		return err
	}
	if headers.Get("X-Revision") != revision || headers.Get("ETag") != file.ETag || headers.Get("Content-Length") != strconv.FormatInt(file.Size, 10) || headers.Get("Location") != "" {
		return integrity("File metadata changed within the pinned release.")
	}
	return integrity("Storage returned conflicting range or ETag. Check this release.")
}
