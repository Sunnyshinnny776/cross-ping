package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const WebAPI = "https://slack.com/api"

// ErrAmbiguous means a publication may already be visible in Slack. Retrying could duplicate it.
var ErrAmbiguous = errors.New("Slack post outcome is unknown")

var (
	errInvalidIdentity  = errors.New("invalid Slack bot identity")
	errInvalidSocketURL = errors.New("invalid Slack Socket Mode URL")
)

var slackTS = regexp.MustCompile(`^[0-9]{1,16}\.[0-9]{6}$`)

// Client issues one request per call. The outbox owner decides whether a post may be retried.
type Client struct {
	http     http.Client
	baseURL  string
	appToken string
	botToken string
}

// NewClient uses WebAPI in production, or the URL and TLS transport of a local Slack test server.
func NewClient(baseURL, appToken, botToken string, transport http.RoundTripper) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"), appToken: appToken, botToken: botToken,
		http: http.Client{Transport: transport, Timeout: 20 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// APIError contains safe diagnostics and, on HTTP 429, the minimum delay before another attempt.
type APIError struct {
	Code       string
	Status     int
	RetryAfter time.Duration
}

func (e *APIError) Error() string { return "Slack Web API: " + e.Code }

type Identity struct {
	TeamID string `json:"team_id"`
	BotID  string `json:"bot_id"`
	UserID string `json:"user_id"`
	User   string `json:"user"`
}

type apiResponse struct {
	Identity
	OK        *bool     `json:"ok"`
	Code      string    `json:"error"`
	URL       string    `json:"url"`
	TS        string    `json:"ts"`
	UploadURL string    `json:"upload_url"`
	FileID    string    `json:"file_id"`
	File      slackFile `json:"file"`
}

func (c *Client) call(ctx context.Context, method, token string, payload any) (apiResponse, error) {
	var body io.Reader
	contentType := "application/x-www-form-urlencoded"
	endpoint := c.baseURL + "/" + method
	verb := http.MethodPost
	if values, ok := payload.(url.Values); ok {
		if method == "files.info" {
			verb = http.MethodGet
			endpoint += "?" + values.Encode()
		} else {
			body = strings.NewReader(values.Encode())
		}
	} else if payload != nil {
		buf, err := json.Marshal(payload)
		if err != nil {
			return apiResponse{}, err
		}
		body = bytes.NewReader(buf)
		contentType = "application/json; charset=utf-8"
	}
	req, err := http.NewRequestWithContext(ctx, verb, endpoint, body)
	if err != nil || req.URL.Scheme != "https" || req.URL.Hostname() == "" || req.URL.User != nil {
		return apiResponse{}, errors.New("invalid Slack API endpoint")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+token)
	if err := ctx.Err(); err != nil {
		return apiResponse{}, err
	}
	post := method == "chat.postMessage" || method == "chat.update" || method == "files.completeUploadExternal"
	afterSubmission := func(cause error) error {
		if post {
			return fmt.Errorf("%w: %w", ErrAmbiguous, cause)
		}
		return cause
	}
	var wrote atomic.Bool
	if post {
		trace := &httptrace.ClientTrace{
			WroteHeaders: func() { wrote.Store(true) },
			WroteRequest: func(httptrace.WroteRequestInfo) { wrote.Store(true) },
		}
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	}
	response, err := c.request(req, c.http.Timeout)
	if errors.Is(err, errCallNotAllowed) {
		return apiResponse{}, err // nothing was sent, so the outcome is certain
	}
	if err != nil {
		cause := errors.New("Slack API request failed")
		if ctx.Err() != nil {
			cause = ctx.Err()
		} else if errors.Is(err, context.DeadlineExceeded) {
			cause = context.DeadlineExceeded
		}
		// Custom transports need not report httptrace events. Silence from one
		// cannot establish that a post was never written.
		transport := c.http.Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		_, standard := transport.(*http.Transport)
		var dnsErr *net.DNSError
		var netErr *net.OpError
		failedToConnect := errors.As(err, &dnsErr) || (errors.As(err, &netErr) && netErr.Op == "dial")
		if wrote.Load() || (!standard && !failedToConnect) {
			cause = afterSubmission(cause)
		}
		return apiResponse{}, cause
	}
	defer response.Body.Close()
	status := response.StatusCode
	if status == http.StatusTooManyRequests {
		seconds, err := strconv.ParseInt(response.Header.Get("Retry-After"), 10, 32)
		if err != nil || seconds < 1 {
			seconds = 1
		}
		return apiResponse{}, &APIError{"ratelimited", status, time.Duration(seconds) * time.Second}
	}
	if status != http.StatusOK {
		failure := &APIError{Code: fmt.Sprintf("HTTP %d", status), Status: status}
		if status >= 500 && status < 600 {
			return apiResponse{}, afterSubmission(failure)
		}
		return apiResponse{}, failure
	}
	const responseLimit = 1 << 20
	buf, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	var reply apiResponse
	if err != nil || len(buf) > responseLimit || json.Unmarshal(buf, &reply) != nil || reply.OK == nil {
		return apiResponse{}, afterSubmission(errors.New("invalid Slack API response"))
	}
	if !*reply.OK {
		if !errorCode.MatchString(reply.Code) {
			reply.Code = "invalid_response"
		}
		return apiResponse{}, &APIError{Code: reply.Code, Status: status}
	}
	return reply, nil
}

func (c *Client) AuthTest(ctx context.Context) (Identity, error) {
	reply, err := c.call(ctx, "auth.test", c.botToken, nil)
	if err != nil {
		return Identity{}, err
	}
	if !teamID.MatchString(reply.TeamID) || !userID.MatchString(reply.UserID) || !botID.MatchString(reply.BotID) {
		return Identity{}, errInvalidIdentity
	}
	return reply.Identity, nil
}

func (c *Client) OpenConnection(ctx context.Context) (string, error) {
	reply, err := c.call(ctx, "apps.connections.open", c.appToken, nil)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(reply.URL)
	if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil {
		return "", errInvalidSocketURL
	}
	return reply.URL, nil
}

type Post struct {
	Channel  string  `json:"channel"`
	Text     string  `json:"text"`
	Blocks   []Block `json:"blocks,omitempty"`
	ThreadTS string  `json:"thread_ts,omitempty"`
}

func (c *Client) PostMessage(ctx context.Context, post Post) (string, error) {
	return c.chat(ctx, "chat.postMessage", post, "")
}

// UpdateRoster renews this device's own roster post. Messages are never edited.
func (c *Client) UpdateRoster(ctx context.Context, post Post, ts string) (string, error) {
	if !slackTS.MatchString(ts) {
		return "", errors.New("invalid Slack message timestamp")
	}
	return c.chat(ctx, "chat.update", post, ts)
}

func (c *Client) chat(ctx context.Context, method string, post Post, ts string) (string, error) {
	if !channelID.MatchString(post.Channel) || post.ThreadTS != "" && !slackTS.MatchString(post.ThreadTS) {
		return "", errors.New("invalid Slack post destination")
	}
	payload := struct {
		Post
		TS          string `json:"ts,omitempty"`
		UnfurlLinks bool   `json:"unfurl_links"`
		UnfurlMedia bool   `json:"unfurl_media"`
	}{Post: post, TS: ts}
	reply, err := c.call(ctx, method, c.botToken, payload)
	if err != nil {
		return "", err
	}
	if !slackTS.MatchString(reply.TS) {
		return "", fmt.Errorf("%w: invalid Slack post response", ErrAmbiguous)
	}
	return reply.TS, nil
}
