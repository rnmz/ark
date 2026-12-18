package shardclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ark/master/app/data"
	"ark/master/app/security"
)

var (
	// ErrNotFound means the shard responded 404 for the requested file.
	ErrNotFound = errors.New("shard file not found")
	// ErrUnavailable means the shard could not be reached.
	ErrUnavailable = errors.New("shard unavailable")
)

// StatusError is returned when a shard responds with an unexpected status code.
type StatusError struct {
	StatusCode int
	Body       string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("shard returned status %d: %s", e.StatusCode, e.Body)
}

// Target identifies a shard endpoint and the shared secret used to sign
// requests to it.
type Target struct {
	URL       string
	SecretKey string
}

// UploadRequest describes a prebuilt multipart/form-data body for POST /file.
// BodySHA256 is the lowercase hex SHA-256 of the exact body bytes.
type UploadRequest struct {
	Body                 io.Reader
	Size                 int64
	BodySHA256           string
	MultipartContentType string
}

// DownloadResponse is a successful streaming download from a shard.
type DownloadResponse struct {
	StatusCode    int
	ContentLength int64
	ContentType   string
	Checksum      string
	Body          io.ReadCloser
}

// Client talks to shard nodes over HTTP using the shard canonical-request
// signature scheme.
type Client struct {
	HTTP     *http.Client
	timeout  time.Duration
	Now      func() time.Time
	NewNonce func() string
}

// New creates a Client. timeout bounds ping and upload requests and the time
// to receive response headers for downloads.
func New(timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}).DialContext,
		ResponseHeaderTimeout: timeout,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   16,
	}
	return &Client{
		HTTP:     &http.Client{Transport: transport},
		timeout:  timeout,
		Now:      time.Now,
		NewNonce: randomNonce,
	}
}

// Ping checks GET /ping on the shard.
func (c *Client) Ping(ctx context.Context, target Target) error {
	urlStr, err := endpoint(target.URL, "/ping")
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, urlStr, nil)
	if err != nil {
		return fmt.Errorf("build ping request: %w", err)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("ping canceled: %w", ctx.Err())
		}
		return fmt.Errorf("%w: ping %s: %v", ErrUnavailable, target.URL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil {
		return fmt.Errorf("read ping response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return &StatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}

	var ping struct {
		Status string `json:"status"`
	}
	if err := jsonv2.Unmarshal(body, &ping); err != nil {
		return fmt.Errorf("decode ping response: %w", err)
	}
	if ping.Status != "ok" {
		return fmt.Errorf("shard ping status = %q, want ok", ping.Status)
	}
	return nil
}

// Upload sends a signed POST /file request and returns the UID assigned by the
// shard.
func (c *Client) Upload(ctx context.Context, target Target, in UploadRequest) (data.UID, error) {
	urlStr, err := endpoint(target.URL, "/file")
	if err != nil {
		return "", err
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, urlStr, in.Body)
	if err != nil {
		return "", fmt.Errorf("build upload request: %w", err)
	}
	req.ContentLength = in.Size
	req.Header.Set("Content-Type", in.MultipartContentType)
	c.sign(req, target.SecretKey, in.BodySHA256)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("upload canceled: %w", ctx.Err())
		}
		return "", fmt.Errorf("%w: upload %s: %v", ErrUnavailable, target.URL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", fmt.Errorf("read upload response: %w", err)
	}
	if resp.StatusCode != http.StatusCreated {
		return "", &StatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}

	var out struct {
		ID string `json:"id"`
	}
	if err := jsonv2.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode upload response: %w", err)
	}
	id, err := data.ParseUID(out.ID)
	if err != nil {
		return "", fmt.Errorf("shard returned invalid id %q: %w", out.ID, err)
	}
	return id, nil
}

// Download sends a signed GET /file/{id} request. The caller must close the
// response body.
func (c *Client) Download(ctx context.Context, target Target, id data.UID) (*DownloadResponse, error) {
	if !id.Valid() {
		return nil, data.ErrInvalidID
	}
	urlStr, err := endpoint(target.URL, "/file/"+id.String())
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, fmt.Errorf("build download request: %w", err)
	}
	c.sign(req, target.SecretKey, security.EmptyBodySHA256)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("download canceled: %w", ctx.Err())
		}
		return nil, fmt.Errorf("%w: download %s: %v", ErrUnavailable, target.URL, err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, strings.TrimSpace(string(body)))
		}
		return nil, &StatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	return &DownloadResponse{
		StatusCode:    resp.StatusCode,
		ContentLength: resp.ContentLength,
		ContentType:   resp.Header.Get("Content-Type"),
		Checksum:      resp.Header.Get("X-Checksum-SHA256"),
		Body:          resp.Body,
	}, nil
}

// Delete sends a signed DELETE /file/{id} request. A 404 is returned as
// ErrNotFound so callers can treat already-deleted replicas as success.
func (c *Client) Delete(ctx context.Context, target Target, id data.UID) error {
	if !id.Valid() {
		return data.ErrInvalidID
	}
	urlStr, err := endpoint(target.URL, "/file/"+id.String())
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodDelete, urlStr, nil)
	if err != nil {
		return fmt.Errorf("build delete request: %w", err)
	}
	c.sign(req, target.SecretKey, security.EmptyBodySHA256)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("delete canceled: %w", ctx.Err())
		}
		return fmt.Errorf("%w: delete %s: %v", ErrUnavailable, target.URL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return fmt.Errorf("read delete response: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusOK:
		return nil
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, strings.TrimSpace(string(body)))
	default:
		return &StatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
}

func (c *Client) sign(req *http.Request, secret, bodySHA256 string) {
	timestamp := strconv.FormatInt(c.Now().Unix(), 10)
	nonce := c.NewNonce()
	target := req.URL.RequestURI()
	sig := hex.EncodeToString(security.SignRequestHash(
		[]byte(secret), req.Method, target, timestamp, nonce, bodySHA256))
	req.Header.Set("X-Signature", sig)
	req.Header.Set("X-Timestamp", timestamp)
	req.Header.Set("X-Nonce", nonce)
}

func endpoint(base, path string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("%w: invalid shard url %q", ErrUnavailable, base)
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func randomNonce() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return hex.EncodeToString(buf[:])
}
