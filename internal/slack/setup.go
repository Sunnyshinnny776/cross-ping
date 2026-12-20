package slack

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/channelsetup"
)

func Setup(ctx context.Context, in io.Reader, out io.Writer) error {
	return channelsetup.Run(ctx, in, out, "slack", editConfig)
}

func editConfig(_ context.Context, f *channelsetup.Form, c *config) error {
	c.AppToken = f.Credential("App Token (Basic Information > App-Level Tokens, xapp-)", c.AppToken, "SLACK_APP_TOKEN")
	c.BotToken = f.Credential("Bot User OAuth Token (OAuth & Permissions, xoxb-)", c.BotToken, "SLACK_BOT_TOKEN")
	if f.Err != nil {
		return f.Err
	}

	if f.Yes("Use a dedicated channel for discovery", c.Discovery != nil || len(c.Agents) == 0) {
		if c.Discovery == nil {
			c.Discovery = &Discovery{}
		}
		d := c.Discovery
		d.Channel = f.Text("Discovery channel ID (C... or G...)", d.Channel)
		d.Name = f.Text("This device's alias (blank or /clear for automatic)", d.Name)
		if d.Name == "/clear" {
			d.Name = ""
		}
	} else {
		c.Discovery = nil
	}
	peers := c.Agents[:0]
	for _, p := range c.Agents {
		if f.Yes(fmt.Sprintf("Remove fixed peer %q", p.Name), false) {
			continue
		}
		if f.Yes(fmt.Sprintf("Edit fixed peer %q", p.Name), false) {
			p = editPeer(f, p)
		}
		peers = append(peers, p)
	}
	if len(peers) == 0 && c.Discovery == nil {
		peers = append(peers, editPeer(f, Peer{Bridge: true}))
	}
	for f.Yes("Add another fixed peer", false) {
		peers = append(peers, editPeer(f, Peer{Bridge: true}))
	}
	c.Agents = peers
	c.Enabled = f.Yes("Start automatically on future agent sessions after enable", c.Enabled)
	if f.Err != nil {
		return f.Err
	}
	resolved, err := c.validated()
	if err != nil {
		return err
	}
	if len(resolved.AppToken) <= len("xapp-") || len(resolved.BotToken) <= len("xoxb-") || strings.ContainsAny(resolved.AppToken+resolved.BotToken, " \t\r\n") {
		return errors.New("Check both Slack tokens and retry setup.")
	}
	byUser := map[string]bool{}
	for _, p := range c.Agents {
		key := p.Channel + "/" + p.UserID
		if byUser[key] || c.Discovery != nil && c.Discovery.Name == p.Name {
			return errors.New("Use distinct device aliases and a unique bot user per channel.")
		}
		byUser[key] = true
	}
	fmt.Fprintf(f.Out, "Slack: App Token from %s, Bot Token from %s, auto-start=%t\n", channelsetup.Source(c.AppToken, "SLACK_APP_TOKEN"), channelsetup.Source(c.BotToken, "SLACK_BOT_TOKEN"), c.Enabled)
	if d := c.Discovery; d != nil {
		fmt.Fprintf(f.Out, "Discovery: %s, device=%s\n", d.Channel, discoveryName(d.Name))
	} else {
		fmt.Fprintln(f.Out, "Discovery off.")
	}
	for _, p := range c.Agents {
		fmt.Fprintf(f.Out, "Fixed peer %s: %s bot_id=%s user_id=%s bridge=%t\n", p.Name, p.Channel, p.BotID, p.UserID, p.Bridge)
	}
	return nil
}

func discoveryName(name string) string {
	if name == "" {
		return "(automatic)"
	}
	return name
}

func editPeer(f *channelsetup.Form, p Peer) Peer {
	p.Name = f.Text("Other device's unique alias (lowercase)", p.Name)
	p.Channel = f.Text("Other app's channel ID (C... or G...)", p.Channel)
	p.BotID = f.Text("Other app's bot_id (B...)", p.BotID)
	p.UserID = f.Text("Other app's bot user_id (U... or W...)", p.UserID)
	return p
}
