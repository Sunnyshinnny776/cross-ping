package channelsetup

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

type settings struct {
	Value string `json:"value"`
	Peers []struct {
		Name string `json:"name"`
	} `json:"peers"`
}

func TestPrivateSaveAndConcurrentEdit(t *testing.T) {
	home := testenv.New(t).CrossPingHome
	s, err := load(home, "slack.json", &settings{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.save(t.Context(), settings{Value: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := s.save(t.Context(), settings{Value: "stale"}); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	var cfg settings
	s, err = load(home, "slack.json", &cfg)
	if err != nil || cfg.Value != "first" {
		t.Fatal("private file not readable", err)
	}
	lock, ok, err := store.TryFileLock(s.path + ".setup.lock")
	if err != nil || !ok {
		t.Fatal(err)
	}
	err = s.save(t.Context(), settings{})
	lock.Release()
	if !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.save(ctx, settings{}); !errors.Is(err, errCancel) {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.save(t.Context(), settings{}); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(s.path); err != nil || string(b) != "{}" {
		t.Fatal("external edit lost")
	}
	if files, err := filepath.Glob(filepath.Join(home, ".setup-*")); err != nil || len(files) != 0 {
		t.Fatal("temporary file left behind")
	}
}

func TestRefuseUnsafeConfig(t *testing.T) {
	home := testenv.New(t).CrossPingHome
	s, err := load(home, "feishu.json", &settings{})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`null`, `[]`, `{bad`, `{"value":"secret","value":"next"}`, `{"Value":"secret"}`, `{"peers":[{"secret":true}]}`, `{}{}`} {
		if err := os.WriteFile(s.path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := load(home, "feishu.json", &settings{}); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe config accepted or disclosed")
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Chmod(s.path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := load(home, "feishu.json", &settings{}); !errors.Is(err, errPrivate) {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := load(home, "new.json", &settings{}); !errors.Is(err, errPrivate) {
		t.Fatal(err)
	}
}

func TestConfirmBeforeSaving(t *testing.T) {
	home := testenv.New(t).CrossPingHome
	edit := func(_ context.Context, f *Form, c *settings) error {
		c.Value = f.Credential("Password", c.Value, "SLACK_APP_TOKEN")
		return f.Err
	}
	for _, answer := range []string{"y", "", "n", "EOF"} {
		var out strings.Builder
		f := &Form{Out: &out, Read: func(prompt string, hidden bool) (string, error) {
			out.WriteString(prompt)
			if hidden {
				return "private-" + answer, nil
			}
			if answer == "EOF" {
				return "", io.EOF
			}
			return answer, nil
		}}
		err := configure(t.Context(), f, "slack", edit)
		if (err == nil) != (answer == "y") || strings.Contains(out.String(), "private-") {
			t.Fatal("confirmation or masking failed", err)
		}
		var cfg settings
		if _, err := load(home, "slack.json", &cfg); err != nil || cfg.Value != "private-y" {
			t.Fatal("saved value changed", err)
		}
	}
}

func TestSetupPreservesLinkedConfigAndTarget(t *testing.T) {
	e := testenv.New(t)
	s, err := load(e.CrossPingHome, "slack.json", &settings{})
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(e.Root, "manual.json")
	if err := os.WriteFile(target, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, s.path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symbolic link privilege unavailable")
		}
		t.Fatal(err)
	}
	if _, err := load(e.CrossPingHome, "slack.json", &settings{}); !errors.Is(err, errLink) {
		t.Fatal("link did not block setup", err)
	}
	if err := s.save(t.Context(), settings{Value: "replacement"}); !errors.Is(err, errChanged) {
		t.Fatal("new link did not block commit", err)
	}
	if name, err := os.Readlink(s.path); err != nil || name != target {
		t.Fatal("link replaced")
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "{}" {
		t.Fatal("link target changed")
	}
}
