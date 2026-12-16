package feishu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/channelsetup"
)

func Setup(ctx context.Context, in io.Reader, out io.Writer) error {
	return channelsetup.Run(ctx, in, out, "feishu", editConfig)
}

func editConfig(ctx context.Context, f *channelsetup.Form, c *config) error {
	previous := *c
	_ = previous.credentials()
	c.AppID = f.Credential("App ID (Feishu Credentials & Basic Info, cli_...)", c.AppID, "FEISHU_APP_ID")
	c.AppSecret = f.Credential("App Secret (Credentials & Basic Info)", c.AppSecret, "FEISHU_APP_SECRET")
	if f.Err != nil {
		return f.Err
	}
	resolved := *c
	if err := resolved.credentials(); err != nil {
		return err
	}
	c.Host = f.Text("This device's unique name", c.Host)
	if f.Err != nil {
		return f.Err
	}
	if !hostName.MatchString(c.Host) {
		return errors.New("Use 1-40 letters, digits, dots, underscores or hyphens, starting with a letter or digit.")
	}
	fmt.Fprintln(f.Out, "Use only the other bot's open_id as seen by THIS app. Never copy the ID from the other machine.")
	c.ChatID = f.Text("Group chat_id (oc_...; blank or /clear if unknown)", c.ChatID)
	if c.ChatID == "/clear" {
		c.ChatID = ""
	}
	if f.Err != nil {
		return f.Err
	}
	if c.ChatID != "" && !chatID.MatchString(c.ChatID) {
		return errors.New("Check the Feishu group chat_id and retry setup.")
	}
	if len(c.Peers) != 0 && (previous.AppID != resolved.AppID || previous.ChatID != c.ChatID) {
		if !f.Yes("App or group changed. Replace the peer list with IDs from this app and group", false) {
			return errors.New("Setup cancelled. Keep the original app and group or reconfigure peers.")
		}
		c.Peers = nil
	}
	peers := c.Peers[:0]
	for _, p := range c.Peers {
		if f.Yes(fmt.Sprintf("Remove peer %q", p.OpenID), false) {
			continue
		}
		if f.Yes(fmt.Sprintf("Edit peer %q", p.OpenID), false) {
			p.OpenID = f.Text("Other bot's open_id (ou_...)", p.OpenID)
			p.Host = peerHost(f, p.Host)
		}
		peers = append(peers, p)
	}
	for f.Err == nil && (len(peers) == 0 || c.ChatID == "" || f.Yes("Add another peer", false)) {
		var p Peer
		if c.ChatID != "" {
			p.OpenID = f.Text("Other bot's open_id (ou_...; blank to discover)", "")
		}
		if p.OpenID == "" {
			if !f.Yes("Connect to Feishu now to discover IDs (no configuration saved yet)", false) {
				if f.Err != nil {
					return f.Err
				}
				return errors.New("Discovery declined. Retry setup with the group and peer IDs.")
			}
			l, err := resolveLayout()
			if err != nil {
				return err
			}
			client := NewClient(OpenAPI, resolved.AppID, resolved.AppSecret, nil)
			c.ChatID, p.OpenID, err = discoverPeer(ctx, l, client, f, c.ChatID)
			if err != nil {
				return err
			}
		}
		p.Host = peerHost(f, "")
		peers = append(peers, p)
	}
	c.Peers = peers
	c.Enabled = f.Yes("Start automatically on future agent sessions after enable", c.Enabled)
	if f.Err != nil {
		return f.Err
	}
	if _, err := c.validated(); err != nil {
		return err
	}
	fmt.Fprintf(f.Out, "Feishu: App ID from %s, App Secret from %s, auto-start=%t\nGroup %s, device %s\n", channelsetup.Source(c.AppID, "FEISHU_APP_ID"), channelsetup.Source(c.AppSecret, "FEISHU_APP_SECRET"), c.Enabled, c.ChatID, c.Host)
	for _, p := range c.Peers {
		fmt.Fprintf(f.Out, "Peer %s (alias %q; empty follows advertised name)\n", p.OpenID, p.Host)
	}
	return nil
}

func peerHost(f *channelsetup.Form, old string) string {
	host := f.Text("Other device's alias (blank or /clear for advertised name)", old)
	if host == "/clear" {
		return ""
	}
	return host
}

func discoverPeer(ctx context.Context, l layout, client *Client, f *channelsetup.Form, group string) (string, string, error) {
	run, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	fmt.Fprintln(f.Out, "Connecting for up to five minutes. Ctrl-C cancels.")
	var peer, name string
	d := &discoverer{out: f.Out, chat: group, found: func(chat, id, label string) {
		group, peer, name = chat, id, label
		cancel()
	}}
	err := listenDiscover(run, l, client, d)
	if errors.Is(err, errDiscoverRunning) {
		return "", "", err
	}
	if ctx.Err() != nil {
		return "", "", errors.New("Discovery cancelled. Configuration unchanged.")
	}
	if peer == "" {
		return "", "", errors.New("Discovery failed. Check the network, app credentials, permissions, event subscription, group and double mention, then retry setup.")
	}
	if !f.Yes(fmt.Sprintf("Confirm group %s and the other bot %q (%s)", group, name, peer), false) {
		return "", "", errors.New("Group or peer not confirmed. Retry setup in the intended group.")
	}
	return group, peer, nil
}
