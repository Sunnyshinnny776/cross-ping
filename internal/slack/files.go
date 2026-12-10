package slack

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
)

type fileShare struct {
	TS     string `json:"ts"`
	Thread string `json:"thread_ts"`
}
type slackFile struct {
	ID       string                            `json:"id"`
	Name     string                            `json:"name"`
	Size     *int64                            `json:"size"`
	User     string                            `json:"user"`
	BotID    string                            `json:"bot_id"`
	Mode     string                            `json:"mode"`
	External bool                              `json:"is_external"`
	URL      string                            `json:"url_private"`
	Download string                            `json:"url_private_download"`
	Shares   map[string]map[string][]fileShare `json:"shares"`
}

type fileProblem string

func (p fileProblem) Error() string { return string(p) }

// fileRetry asks for another try. A throttle makes everything wait; waiting means that the file
// is not visible yet rather than failing.
type fileRetry struct {
	delay             time.Duration
	throttle, waiting bool
}

func (e fileRetry) Error() string { return "Slack file transfer is pending." }

// Only safe, bounded error codes cross the wire. Network diagnostics and signed URLs never do.
func fileFailure(err error) error {
	if err == nil {
		return nil
	}
	var p fileProblem
	var retry fileRetry
	var api *APIError
	switch {
	case errors.As(err, &p), errors.As(err, &retry), errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &api):
		if api.RetryAfter > 0 {
			return fileRetry{delay: api.RetryAfter, throttle: true}
		}
		if api.Status >= 500 || api.Code == "request_timeout" || api.Code == "internal_error" || api.Code == "service_unavailable" {
			return fileRetry{delay: 5 * time.Second}
		}
		if errorCode.MatchString(api.Code) {
			return fileProblem(api.Code)
		}
		return fileProblem("file_transfer_failed")
	case errors.Is(err, io.ErrUnexpectedEOF):
		return fileProblem("file_size_mismatch")
	case errors.Is(err, context.DeadlineExceeded), err.Error() == "Slack API request failed":
		return fileRetry{delay: 5 * time.Second}
	case errorCode.MatchString(err.Error()):
		return fileProblem(err.Error())
	default:
		return fileProblem("cannot_save_attachment")
	}
}

func trustedFileURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), "files.slack.com") &&
		(u.Port() == "" || u.Port() == "443") && u.User == nil && u.Fragment == ""
}

func (c *Client) fileRequest(ctx context.Context, raw string, upload bool, data []byte) (io.ReadCloser, error) {
	if !trustedFileURL(raw) {
		return nil, fileProblem("untrusted_slack_file_url")
	}
	method := http.MethodGet
	var body io.Reader
	if upload {
		method = http.MethodPost
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, body)
	if err != nil {
		return nil, fileProblem("untrusted_slack_file_url")
	}
	if upload {
		req.Header.Set("Content-Type", "application/octet-stream")
	} else {
		req.Header.Set("Authorization", "Bearer "+c.botToken)
	}
	resp, err := c.request(req, 120*time.Second)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fileRetry{delay: 5 * time.Second}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		switch {
		case resp.StatusCode == 429:
			sec, _ := strconv.ParseInt(resp.Header.Get("Retry-After"), 10, 32)
			return nil, fileRetry{delay: time.Duration(max(int64(1), sec)) * time.Second, throttle: true}
		case resp.StatusCode >= 500:
			return nil, fileRetry{delay: 5 * time.Second}
		default:
			return nil, fileProblem("file_transfer_failed")
		}
	}
	return resp.Body, nil
}

func (c *Client) upload(ctx context.Context, name string, data []byte, allowed func() error) (string, error) {
	r, err := c.call(ctx, "files.getUploadURLExternal", c.botToken, url.Values{"filename": {name}, "length": {strconv.Itoa(len(data))}})
	if err != nil {
		return "", fileFailure(err)
	}
	if !fileID.MatchString(r.FileID) {
		return "", fileProblem("invalid_file_id")
	}
	if err = allowed(); err != nil {
		return "", err
	}
	body, err := c.fileRequest(ctx, r.UploadURL, true, data)
	if err != nil {
		return "", err
	}
	defer body.Close()
	n, err := io.Copy(io.Discard, io.LimitReader(body, (64<<10)+1))
	if err != nil {
		return "", fileRetry{delay: 5 * time.Second}
	}
	if n > 64<<10 {
		return "", fileProblem("file_transfer_failed")
	}
	return r.FileID, nil
}

func (c *Client) info(ctx context.Context, id string, owner Peer) (slackFile, error) {
	if !fileID.MatchString(id) {
		return slackFile{}, fileProblem("invalid_file_id")
	}
	r, err := c.call(ctx, "files.info", c.botToken, url.Values{"file": {id}})
	if err != nil {
		return slackFile{}, fileFailure(err)
	}
	f := r.File
	if f.ID != id || f.External || (f.Mode != "hosted" && f.Mode != "snippet") ||
		(f.BotID == "" && f.User == "") || (f.BotID != "" && f.BotID != owner.BotID) || (f.User != "" && f.User != owner.UserID) {
		return slackFile{}, fileProblem("invalid_file_owner_or_type")
	}
	if f.Size == nil || *f.Size < 0 {
		return slackFile{}, fileProblem("file_size_mismatch")
	}
	return f, nil
}

func (f slackFile) sharedParent(channel, parent string, root bool) string {
	for _, scope := range []string{"public", "private"} {
		for _, s := range f.Shares[scope][channel] {
			t := s.Thread
			if t == "" {
				t = s.TS
			}
			if slackTS.MatchString(s.TS) && slackTS.MatchString(t) && (parent == "" || t == parent) && (!root || t == s.TS) {
				return t
			}
		}
	}
	return ""
}

func (a *adapter) downloadFiles(ctx context.Context, item stagedEvent, peer Peer, ids []string, mid, parent string, root bool) ([]string, error) {
	if len(ids) == 0 || len(ids) > attach.MaxFiles {
		return nil, fileProblem("invalid_file_list")
	}
	manifest := make([]attach.Download, 0, len(ids))
	urls := make(map[string]string)
	for _, id := range ids {
		if _, duplicate := urls[id]; duplicate {
			return nil, fileProblem("invalid_file_id")
		}
		f, err := a.client.info(ctx, id, peer)
		if err == nil && f.sharedParent(peer.Channel, parent, root) == "" {
			err = fileProblem("file_share_not_visible")
		}
		if err != nil {
			eventTime, parse := stamp(item.Event.TS)
			age := time.Since(time.UnixMicro(eventTime))
			if parse == nil && age >= 0 && age < time.Minute && (errors.Is(err, fileProblem("file_not_found")) || errors.Is(err, fileProblem("file_share_not_visible"))) {
				return nil, fileRetry{delay: 3 * time.Second, waiting: true}
			}
			return nil, err
		}
		raw := f.Download
		if raw == "" {
			raw = f.URL
		}
		if !trustedFileURL(raw) {
			return nil, fileProblem("untrusted_slack_file_url")
		}
		urls[id] = raw
		manifest = append(manifest, attach.Download{ID: id, Name: f.Name, Size: *f.Size})
	}
	files, err := attach.SaveDownloads(item.Day, mid, manifest, func(id string) (io.ReadCloser, error) { return a.client.fileRequest(ctx, urls[id], false, nil) })
	return files, fileFailure(err)
}

type sharedID struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func (c *Client) completeFiles(ctx context.Context, files []sharedID, channel, parent, comment string) error {
	_, err := c.call(ctx, "files.completeUploadExternal", c.botToken, struct {
		Files   []sharedID `json:"files"`
		Channel string     `json:"channel_id"`
		Parent  string     `json:"thread_ts,omitempty"`
		Comment string     `json:"initial_comment"`
	}{files, channel, parent, comment})
	return err
}
