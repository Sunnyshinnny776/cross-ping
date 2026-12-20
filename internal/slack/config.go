package slack

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Peer struct {
	Name    string `json:"name"`
	Channel string `json:"channel"`
	BotID   string `json:"bot_id"`
	UserID  string `json:"user_id"`
	Bridge  bool   `json:"bridge"`
}
type Discovery struct {
	Channel string `json:"channel"`
	Name    string `json:"name"`
}
type config struct {
	Enabled   bool       `json:"enabled"`
	AppToken  string     `json:"app_token"`
	BotToken  string     `json:"bot_token"`
	Discovery *Discovery `json:"discovery"`
	Agents    []Peer     `json:"agents"`
}

func readConfigFile(home string, dst any) error {
	f, err := os.OpenFile(filepath.Join(home, "slack.json"), os.O_RDONLY|nonblock, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || !privateConfig(st) {
		return errors.New("Restrict slack.json to the current user.")
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, dst) != nil {
		return errors.New("Invalid slack.json configuration.")
	}
	return nil
}

func autoStartEnabled(home string) bool {
	var setting struct {
		Enabled bool `json:"enabled"`
	}
	return readConfigFile(home, &setting) == nil && setting.Enabled
}

func readConfig(home string) (config, error) {
	return readRunConfig(home, false)
}

func readRunConfig(home string, auto bool) (config, error) {
	var c config
	if err := readConfigFile(home, &c); err != nil {
		return config{}, err
	}
	if auto && !c.Enabled {
		return c, nil
	}
	return c.validated()
}

// Validate a copy so environment credentials never become file values.
func (c config) validated() (config, error) {
	if c.Discovery == nil && len(c.Agents) == 0 {
		return c, errors.New("Configure a discovery channel or a unique peer in slack.json.")
	}
	if d := c.Discovery; d != nil && (!channelID.MatchString(d.Channel) || d.Name != "" && !hostName.MatchString(d.Name)) {
		return c, errors.New("Invalid discovery channel or host name.")
	}
	aliases, endpoints := map[string]bool{}, map[string]bool{}
	for _, p := range c.Agents {
		key := p.Channel + "/" + p.BotID
		if !sessionName.MatchString(p.Name) || !channelID.MatchString(p.Channel) || !botID.MatchString(p.BotID) || !userID.MatchString(p.UserID) || aliases[p.Name] || endpoints[key] {
			return c, errors.New("Configure a unique Slack peer with a valid name, channel, bot and user.")
		}
		aliases[p.Name], endpoints[key] = true, true
	}
	if c.AppToken == "" {
		c.AppToken = os.Getenv("SLACK_APP_TOKEN")
	}
	if c.BotToken == "" {
		c.BotToken = os.Getenv("SLACK_BOT_TOKEN")
	}
	if !strings.HasPrefix(c.AppToken, "xapp-") || !strings.HasPrefix(c.BotToken, "xoxb-") {
		return c, errors.New("Set the Slack app and bot tokens.")
	}
	return c, nil
}
