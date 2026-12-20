package feishu

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

type Peer struct {
	OpenID string `json:"open_id"`
	Host   string `json:"host,omitempty"`
}

type config struct {
	Enabled   bool   `json:"enabled"`
	AppID     string `json:"app_id"`
	AppSecret string `json:"app_secret"`
	ChatID    string `json:"chat_id"`
	Host      string `json:"host"`
	Peers     []Peer `json:"peers"`
}

func readConfigFile(home string, dst any) error {
	f, err := os.OpenFile(filepath.Join(home, "feishu.json"), os.O_RDONLY|nonblock, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || !privateConfig(st) {
		return errors.New("Restrict feishu.json to the current user.")
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, dst) != nil {
		return errors.New("Invalid feishu.json configuration.")
	}
	return nil
}

func autoStartEnabled(home string) bool {
	var setting struct {
		Enabled bool `json:"enabled"`
	}
	return readConfigFile(home, &setting) == nil && setting.Enabled
}

// credentials resolves each credential independently from JSON, then the environment.
func (c *config) credentials() error {
	if c.AppID == "" {
		c.AppID = os.Getenv("FEISHU_APP_ID")
	}
	if c.AppSecret == "" {
		c.AppSecret = os.Getenv("FEISHU_APP_SECRET")
	}
	if !appID.MatchString(c.AppID) || c.AppSecret == "" || len(c.AppSecret) > 256 {
		return errors.New("Set the Feishu app ID and secret.")
	}
	return nil
}

// readCredentials is enough for discover, which needs no group or peers.
func readCredentials(home string) (config, error) {
	var c config
	if err := readConfigFile(home, &c); err != nil && !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	return c, c.credentials()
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
	if !chatID.MatchString(c.ChatID) || !hostName.MatchString(c.Host) || len(c.Peers) == 0 {
		return c, errors.New("Configure chat_id, host and at least one peer in feishu.json.")
	}
	ids, hosts := map[string]bool{}, map[string]bool{c.Host: true}
	for _, p := range c.Peers {
		if !openID.MatchString(p.OpenID) || ids[p.OpenID] || p.Host != "" && (!hostName.MatchString(p.Host) || hosts[p.Host]) {
			return c, errors.New("Configure each Feishu peer with a unique open_id and host.")
		}
		ids[p.OpenID] = true
		if p.Host != "" {
			hosts[p.Host] = true
		}
	}
	return c, c.credentials()
}

func readConfig(home string) (config, error) { return readRunConfig(home, false) }
