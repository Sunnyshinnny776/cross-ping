package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const OpenAPI = "https://open.feishu.cn"

// ErrAmbiguous means a post may already be visible in the group.
var ErrAmbiguous = errors.New("Feishu post outcome is unknown")

var (
	errInvalidIdentity = errors.New("invalid Feishu bot identity")
	errInvalidSocket   = errors.New("invalid Feishu long-connection URL")
)

// Feishu codes for an expired or missing tenant access token, and for throttling.
var (
	tokenCodes    = map[int]bool{99991661: true, 99991663: true, 99991668: true}
	throttleCodes = map[int]bool{99991400: true, 11232: true, 230020: true}
)

// APIError carries safe diagnostics: an HTTP status or a Feishu code, never a message body.
type APIError struct {
	Code       int
	Status     int
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.Code != 0 {
		return "Feishu API: code " + strconv.Itoa(e.Code)
	}
	return "Feishu API: HTTP " + strconv.Itoa(e.Status)
}

// Client issues one request per call, refreshing the tenant token as needed. The outbox
// owner decides whether a post may be retried.
type Client struct {
	http    http.Client
	baseURL string
	app     string
	secret  string

	mu      sync.Mutex
	token   string
	expires time.Time
}

// NewClient uses OpenAPI in production, or the URL and TLS transport of a local test server.
func NewClient(baseURL, app, secret string, transport http.RoundTripper) *Client {
	return &Client{baseURL: baseURL, app: app, secret: secret,
		http: http.Client{Transport: transport, Timeout: 20 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type envelope struct {
	Code  *int            `json:"code"`
	Data  json.RawMessage `json:"data"`
	Token string          `json:"tenant_access_token"`
	Exp   int64           `json:"expire"`
	Bot   json.RawMessage `json:"bot"`
}

// do sends one request. post marks a publication whose failure after submission is ambiguous.
func (c *Client) do(ctx context.Context, verb, path, token string, payload any, post bool) (envelope, error) {
	var body io.Reader
	if payload != nil {
		buf, err := marshal(payload)
		if err != nil {
			return envelope{}, err
		}
		body = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, verb, c.baseURL+path, body)
	if err != nil || req.URL.Scheme != "https" || req.URL.Hostname() == "" || req.URL.User != nil {
		return envelope{}, errors.New("invalid Feishu API endpoint")
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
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
		return envelope{}, err // nothing was sent, so the outcome is certain
	}
	if err != nil {
		cause := errors.New("Feishu API request failed")
		if ctx.Err() != nil {
			cause = ctx.Err()
		}
		transport := c.http.Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		_, standard := transport.(*http.Transport)
		var dnsErr *net.DNSError
		var netErr *net.OpError
		failedToConnect := errors.As(err, &dnsErr) || errors.As(err, &netErr) && netErr.Op == "dial"
		if wrote.Load() || !standard && !failedToConnect {
			cause = afterSubmission(cause)
		}
		return envelope{}, cause
	}
	defer response.Body.Close()
	status := response.StatusCode
	if status == http.StatusTooManyRequests {
		return envelope{}, &APIError{Status: status, RetryAfter: resetAfter(response.Header)}
	}
	const limit = 1 << 20
	buf, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	var reply envelope
	decoded := err == nil && len(buf) <= limit && json.Unmarshal(buf, &reply) == nil && reply.Code != nil
	if status >= 500 {
		return envelope{}, afterSubmission(&APIError{Status: status})
	}
	if !decoded {
		if status != http.StatusOK {
			return envelope{}, &APIError{Status: status}
		}
		return envelope{}, afterSubmission(errors.New("invalid Feishu API response"))
	}
	if *reply.Code != 0 {
		e := &APIError{Code: *reply.Code, Status: status}
		if throttleCodes[e.Code] {
			e.RetryAfter = resetAfter(response.Header)
		}
		return envelope{}, e
	}
	if status != http.StatusOK {
		return envelope{}, &APIError{Status: status}
	}
	return reply, nil
}

func resetAfter(h http.Header) time.Duration {
	seconds, err := strconv.ParseInt(h.Get("x-ogw-ratelimit-reset"), 10, 32)
	if err != nil || seconds < 1 {
		seconds = 1
	}
	return time.Duration(seconds) * time.Second
}

func (c *Client) tenantToken(ctx context.Context, renew bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !renew && c.token != "" && time.Until(c.expires) > 5*time.Minute {
		return c.token, nil
	}
	reply, err := c.do(ctx, http.MethodPost, "/open-apis/auth/v3/tenant_access_token/internal", "",
		map[string]string{"app_id": c.app, "app_secret": c.secret}, false)
	if err != nil {
		return "", err
	}
	if reply.Token == "" || reply.Exp <= 0 {
		return "", errors.New("invalid Feishu tenant token response")
	}
	c.token, c.expires = reply.Token, time.Now().Add(time.Duration(reply.Exp)*time.Second)
	return c.token, nil
}

// authorized calls the API with the tenant token, renewing it once if Feishu rejects it.
// A rejected token is a definite refusal, so a post is retried safely.
func (c *Client) authorized(ctx context.Context, verb, path string, payload any, post bool) (envelope, error) {
	for renew := false; ; renew = true {
		token, err := c.tenantToken(ctx, renew)
		if err != nil {
			return envelope{}, err
		}
		reply, err := c.do(ctx, verb, path, token, payload, post)
		var api *APIError
		if renew || !errors.As(err, &api) || !tokenCodes[api.Code] {
			return reply, err
		}
	}
}

// BotOpenID returns this app's own bot open_id, as the app sees it.
func (c *Client) BotOpenID(ctx context.Context) (string, error) {
	reply, err := c.authorized(ctx, http.MethodGet, "/open-apis/bot/v3/info", nil, false)
	if err != nil {
		return "", err
	}
	var bot struct {
		OpenID string `json:"open_id"`
	}
	if json.Unmarshal(reply.Bot, &bot) != nil || !openID.MatchString(bot.OpenID) {
		return "", errInvalidIdentity
	}
	return bot.OpenID, nil
}

type socketConfig struct {
	PingInterval int `json:"PingInterval"`
}

// Endpoint returns a fresh long-connection URL and the server's ping interval.
func (c *Client) Endpoint(ctx context.Context) (string, time.Duration, error) {
	reply, err := c.do(ctx, http.MethodPost, "/callback/ws/endpoint", "", map[string]string{"AppID": c.app, "AppSecret": c.secret}, false)
	if err != nil {
		return "", 0, err
	}
	var data struct {
		URL    string        `json:"URL"`
		Config *socketConfig `json:"ClientConfig"`
	}
	if json.Unmarshal(reply.Data, &data) != nil {
		return "", 0, errInvalidSocket
	}
	u, err := url.Parse(data.URL)
	if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil {
		return "", 0, errInvalidSocket
	}
	var interval time.Duration
	if data.Config != nil && data.Config.PingInterval > 0 {
		interval = time.Duration(data.Config.PingInterval) * time.Second
	}
	return data.URL, interval, nil
}

// Sent describes a message Feishu accepted.
type Sent struct {
	MessageID string `json:"message_id"`
	RootID    string `json:"root_id"`
	CreateMs  string `json:"create_time"`
}

// SendFile posts one uploaded file as a file message.
func (c *Client) SendFile(ctx context.Context, chat, root, key, uuid string) (Sent, error) {
	if !fileKey.MatchString(key) {
		return Sent{}, errors.New("invalid Feishu file key")
	}
	return c.Send(ctx, chat, root, outgoing{"file", map[string]string{"file_key": key}}, uuid)
}

// Send posts a message to the group, or as a reply to root when it is set. uuid makes
// repeated attempts of the same post idempotent at Feishu for about an hour.
func (c *Client) Send(ctx context.Context, chat, root string, message outgoing, uuid string) (Sent, error) {
	if !chatID.MatchString(chat) || root != "" && !feishuMsgID.MatchString(root) || len(uuid) > 50 {
		return Sent{}, errors.New("invalid Feishu post destination")
	}
	content, err := marshal(message.content)
	if err != nil {
		return Sent{}, err
	}
	payload := map[string]any{"msg_type": message.kind, "content": string(content)}
	if uuid != "" {
		payload["uuid"] = uuid
	}
	path := "/open-apis/im/v1/messages?receive_id_type=chat_id"
	if root == "" {
		payload["receive_id"] = chat
	} else {
		path = "/open-apis/im/v1/messages/" + root + "/reply"
		payload["reply_in_thread"] = false
	}
	reply, err := c.authorized(ctx, http.MethodPost, path, payload, true)
	if err != nil {
		return Sent{}, err
	}
	var sent Sent
	if json.Unmarshal(reply.Data, &sent) != nil || !feishuMsgID.MatchString(sent.MessageID) {
		return Sent{}, fmt.Errorf("%w: invalid Feishu post response", ErrAmbiguous)
	}
	return sent, nil
}

// scopeCodes are Feishu's answers for an app that lacks a required permission.
var scopeCodes = map[int]bool{99991672: true, 99991679: true}

// missingScope explains a permission refusal without echoing any credential.
func missingScope(err error) bool {
	var api *APIError
	return errors.As(err, &api) && scopeCodes[api.Code]
}

// Upload stores one file and returns its key. Feishu refuses empty files and files over
// MaxFileBytes. An orphaned upload is harmless, so a failure is never ambiguous.
func (c *Client) Upload(ctx context.Context, name string, data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxFileBytes {
		return "", errors.New("invalid Feishu upload size")
	}
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	_ = w.WriteField("file_type", "stream")
	_ = w.WriteField("file_name", name)
	part, err := w.CreateFormFile("file", name)
	if err == nil {
		_, err = part.Write(data)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return "", err
	}
	for renew := false; ; renew = true {
		token, err := c.tenantToken(ctx, renew)
		if err != nil {
			return "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/open-apis/im/v1/files", bytes.NewReader(form.Bytes()))
		if err != nil || req.URL.Scheme != "https" {
			return "", errors.New("invalid Feishu API endpoint")
		}
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		reply, err := c.exchange(req)
		var api *APIError
		if !renew && errors.As(err, &api) && tokenCodes[api.Code] {
			continue
		}
		if err != nil {
			return "", err
		}
		var data struct {
			FileKey string `json:"file_key"`
		}
		if json.Unmarshal(reply.Data, &data) != nil || !fileKey.MatchString(data.FileKey) {
			return "", errors.New("invalid Feishu upload response")
		}
		return data.FileKey, nil
	}
}

// transferTimeout bounds one file upload or download, as for Slack. The 20 s of an ordinary
// call would cut off a file near MaxFileBytes on a slower link.
const transferTimeout = 120 * time.Second

// exchange sends a prepared upload and decodes the JSON envelope.
func (c *Client) exchange(req *http.Request) (envelope, error) {
	response, err := c.request(req, transferTimeout)
	if err != nil {
		return envelope{}, errors.New("Feishu API request failed")
	}
	return decode(response)
}

// decode reads a JSON envelope and closes the response body.
func decode(response *http.Response) (envelope, error) {
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		return envelope{}, &APIError{Status: response.StatusCode, RetryAfter: resetAfter(response.Header)}
	}
	buf, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	var reply envelope
	if err != nil || json.Unmarshal(buf, &reply) != nil || reply.Code == nil {
		return envelope{}, &APIError{Status: response.StatusCode}
	}
	if *reply.Code != 0 {
		e := &APIError{Code: *reply.Code, Status: response.StatusCode}
		if throttleCodes[e.Code] {
			e.RetryAfter = resetAfter(response.Header)
		}
		return envelope{}, e
	}
	if response.StatusCode != http.StatusOK {
		return envelope{}, &APIError{Status: response.StatusCode}
	}
	return reply, nil
}

// errFileSize reports a download whose length differs from the declared size.
var errFileSize = errors.New("file_size_mismatch")

// Download fetches one file of a message, reading at most size bytes and requiring
// exactly that many. Feishu answers errors as JSON.
func (c *Client) Download(ctx context.Context, message, key string, size int64) ([]byte, error) {
	if !feishuMsgID.MatchString(message) || !fileKey.MatchString(key) || size < 1 || size > MaxFileBytes {
		return nil, errors.New("invalid Feishu file reference")
	}
	for renew := false; ; renew = true {
		token, err := c.tenantToken(ctx, renew)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/open-apis/im/v1/messages/"+message+"/resources/"+key+"?type=file", nil)
		if err != nil || req.URL.Scheme != "https" {
			return nil, errors.New("invalid Feishu API endpoint")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		response, err := c.request(req, transferTimeout)
		if err != nil {
			return nil, errors.New("Feishu download failed")
		}
		if response.StatusCode != http.StatusOK || strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") {
			_, err = decode(response)
			var api *APIError
			if !renew && errors.As(err, &api) && tokenCodes[api.Code] {
				continue
			}
			if err == nil {
				err = errors.New("Feishu download failed")
			}
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, size+1))
		response.Body.Close()
		if err != nil {
			return nil, errors.New("Feishu download failed")
		}
		if int64(len(data)) != size {
			return nil, errFileSize
		}
		return data, nil
	}
}

// FileMessage is one file message as this app sees it. A file key is scoped to the app
// that reads it, so the receiver must take its own key from here.
type FileMessage struct {
	MessageID, Root, Chat, Type string
	SenderType, SenderIDType    string
	SenderID                    string
	FileKey                     string
}

// ReadMessage reads one message with the tenant token.
func (c *Client) ReadMessage(ctx context.Context, id string) (FileMessage, error) {
	if !feishuMsgID.MatchString(id) {
		return FileMessage{}, errors.New("invalid Feishu message ID")
	}
	reply, err := c.authorized(ctx, http.MethodGet, "/open-apis/im/v1/messages/"+id, nil, false)
	if err != nil {
		return FileMessage{}, err
	}
	var data struct {
		Items []struct {
			MessageID string `json:"message_id"`
			RootID    string `json:"root_id"`
			ChatID    string `json:"chat_id"`
			MsgType   string `json:"msg_type"`
			Sender    struct {
				ID         string `json:"id"`
				IDType     string `json:"id_type"`
				SenderType string `json:"sender_type"`
			} `json:"sender"`
			Body struct {
				Content string `json:"content"`
			} `json:"body"`
		} `json:"items"`
	}
	if json.Unmarshal(reply.Data, &data) != nil || len(data.Items) != 1 || data.Items[0].MessageID != id {
		return FileMessage{}, errors.New("invalid Feishu message response")
	}
	item := data.Items[0]
	m := FileMessage{MessageID: id, Root: item.RootID, Chat: item.ChatID, Type: item.MsgType,
		SenderType: item.Sender.SenderType, SenderIDType: item.Sender.IDType, SenderID: item.Sender.ID}
	if item.MsgType == "file" {
		var content struct {
			FileKey string `json:"file_key"`
		}
		if json.Unmarshal([]byte(item.Body.Content), &content) == nil {
			m.FileKey = content.FileKey
		}
	}
	return m, nil
}
