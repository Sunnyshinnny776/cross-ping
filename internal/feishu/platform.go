package feishu

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// platformCall is an HTTP method and a path whose {message} and {file} segments stand for
// a validated message ID and file key.
type platformCall struct{ method, path string }

// platformCalls records the Feishu Open API calls cross-ping uses. Whether a capability
// belongs here depends on one question: does what it makes a person or agent believe really
// happen in cross-ping? What the platform offers or permits does not matter.
// A delivered message cannot be taken back, for example, so a recall would mislead. Judge a
// new call by that question first, then add it.
var platformCalls = []platformCall{
	{http.MethodPost, "/open-apis/auth/v3/tenant_access_token/internal"},
	{http.MethodGet, "/open-apis/bot/v3/info"},
	{http.MethodPost, "/callback/ws/endpoint"},
	{http.MethodPost, "/open-apis/im/v1/messages"},
	{http.MethodPost, "/open-apis/im/v1/messages/{message}/reply"},
	{http.MethodGet, "/open-apis/im/v1/messages/{message}"},
	{http.MethodPost, "/open-apis/im/v1/files"},
	{http.MethodGet, "/open-apis/im/v1/messages/{message}/resources/{file}"},
}

var errCallNotAllowed = errors.New("This Feishu call isn't part of cross-ping.")

func (p platformCall) matches(method, path string) bool {
	want, got := strings.Split(p.path, "/"), strings.Split(path, "/")
	if method != p.method || len(want) != len(got) {
		return false
	}
	for i, segment := range want {
		switch segment {
		case "{message}":
			if !feishuMsgID.MatchString(got[i]) {
				return false
			}
		case "{file}":
			if !fileKey.MatchString(got[i]) {
				return false
			}
		default:
			if got[i] != segment {
				return false
			}
		}
	}
	return true
}

// permit checks a request against platformCalls before anything is sent.
func (c *Client) permit(req *http.Request) error {
	base, err := url.Parse(c.baseURL)
	if err != nil || req.URL.Scheme != base.Scheme || req.URL.Host != base.Host {
		return errCallNotAllowed
	}
	for _, call := range platformCalls {
		if call.matches(req.Method, req.URL.EscapedPath()) {
			return nil
		}
	}
	return errCallNotAllowed
}

// request is the package's only HTTP request exit.
func (c *Client) request(req *http.Request, timeout time.Duration) (*http.Response, error) {
	if err := c.permit(req); err != nil {
		return nil, err
	}
	client := http.Client{Transport: c.http.Transport, Timeout: timeout, CheckRedirect: c.http.CheckRedirect}
	return client.Do(req)
}
