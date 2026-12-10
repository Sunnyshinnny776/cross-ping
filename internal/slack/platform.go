package slack

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// platformCalls records the Slack Web API methods cross-ping uses. Whether a capability
// belongs here depends on one question: does what it makes a person or agent believe really
// happen in cross-ping? What the platform offers or permits does not matter.
// A delivered message cannot be taken back, for example, so a recall would mislead. Judge a
// new call by that question first, then add it.
// File bytes go to files.slack.com alone, under trustedFileURL.
var platformCalls = map[string]string{
	"auth.test":                    http.MethodPost,
	"apps.connections.open":        http.MethodPost,
	"chat.postMessage":             http.MethodPost,
	"chat.update":                  http.MethodPost, // this device's own roster only
	"files.getUploadURLExternal":   http.MethodPost,
	"files.completeUploadExternal": http.MethodPost,
	"files.info":                   http.MethodGet,
}

var errCallNotAllowed = errors.New("This Slack call isn't part of cross-ping.")

// permit checks a request against platformCalls before anything is sent.
func (c *Client) permit(req *http.Request) error {
	if trustedFileURL(req.URL.String()) {
		if req.Method == http.MethodGet || req.Method == http.MethodPost {
			return nil
		}
		return errCallNotAllowed
	}
	base, err := url.Parse(c.baseURL)
	if err != nil || req.URL.Scheme != base.Scheme || req.URL.Host != base.Host {
		return errCallNotAllowed
	}
	method, ok := strings.CutPrefix(req.URL.EscapedPath(), base.EscapedPath()+"/")
	if verb, listed := platformCalls[method]; !ok || !listed || verb != req.Method {
		return errCallNotAllowed
	}
	if method == "chat.update" && !updatesRoster(req) {
		return errCallNotAllowed
	}
	return nil
}

var addressedWire = regexp.MustCompile(`^<@([UW][A-Z0-9]+)> `)

// updatesRoster reports whether a chat.update body carries a roster, never a message.
func updatesRoster(req *http.Request) bool {
	if req.GetBody == nil {
		return false
	}
	body, err := req.GetBody()
	if err != nil {
		return false
	}
	defer body.Close()
	var post Post
	if json.NewDecoder(body).Decode(&post) != nil {
		return false
	}
	user := ""
	if m := addressedWire.FindStringSubmatch(post.Text); m != nil {
		user = m[1]
	}
	packet, err := DecodePacket(user, post.Text)
	return err == nil && packet.Type == "roster"
}

// request is the package's only HTTP request exit.
func (c *Client) request(req *http.Request, timeout time.Duration) (*http.Response, error) {
	if err := c.permit(req); err != nil {
		return nil, err
	}
	client := http.Client{Transport: c.http.Transport, Timeout: timeout, CheckRedirect: c.http.CheckRedirect}
	return client.Do(req)
}
