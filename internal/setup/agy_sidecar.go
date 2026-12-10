package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// The Antigravity App starts the Sidecars enabled in config/config.json of its default root
// (~/.gemini); each lives in config/sidecars/<name>/sidecar.json.
const (
	sidecarName        = "cross-ping"
	sidecarDescription = "cross-ping delivery for Antigravity App"
	// SidecarCommand is the hidden subcommand the App starts.
	SidecarCommand = "agy-app-sidecar"
)

type sidecarManifest struct {
	DisplayName   string            `json:"display_name"`
	Description   string            `json:"description"`
	Command       string            `json:"command"`
	Args          []string          `json:"args"`
	RestartPolicy string            `json:"restart_policy"`
	Env           map[string]string `json:"env,omitempty"`
}

// appHome reports whether h is the App's default root, the only one whose Sidecars it starts.
func appHome(h Home) bool {
	if h.Provider != "agy" {
		return false
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	path, err := filepath.EvalSymlinks(filepath.Join(user, ".gemini"))
	return err == nil && path == h.Path
}

func ownsSidecar(data []byte) bool {
	var m sidecarManifest
	return json.Unmarshal(data, &m) == nil && m.Description == sidecarDescription && slices.Equal(m.Args, []string{SidecarCommand})
}

func sidecarCollision(path string) error {
	return fmt.Errorf("%s: Antigravity Sidecar name %s is already in use", path, sidecarName)
}

// sidecarFiles prepares the manifest and the config.json entry, in the order to save them: the
// manifest first on enable and last on disable, so that an interrupted run leaves a manifest that
// the next disable recognizes. A manifest or entry that cross-ping does not own is an error on
// enable and is left alone on disable.
func sidecarFiles(h Home, action, binary string) ([]*configFile, error) {
	manifest, err := loadConfig(filepath.Join(h.Path, "config", "sidecars", sidecarName, "sidecar.json"))
	if err != nil {
		return nil, err
	}
	owned := manifest.exists && ownsSidecar(manifest.before)
	if action == "disable" && !owned {
		return nil, nil
	}
	if manifest.exists && !owned {
		return nil, sidecarCollision(manifest.path)
	}
	config, err := loadConfig(filepath.Join(h.Path, "config", "config.json"))
	if err != nil {
		return nil, err
	}
	err = config.edit(func(o *orderedObject) error {
		if v := o.get("sidecars"); v != nil && v.Kind() != '{' {
			return sidecarCollision(config.path)
		}
		return editChild(o, "sidecars", func(sidecars *orderedObject) error {
			entry := sidecars.get(sidecarName)
			if action == "disable" {
				sidecars.set(sidecarName, nil)
				return nil
			}
			if entry != nil && (!owned || entry.Kind() != '{') {
				return sidecarCollision(config.path)
			}
			return editChild(sidecars, sidecarName, func(e *orderedObject) error {
				if !sameJSON(e.get("enabled"), raw(true)) {
					e.set("enabled", raw(true))
				}
				return nil
			})
		})
	})
	if err != nil {
		return nil, err
	}
	if action == "disable" {
		manifest.remove = true
		return []*configFile{config, manifest}, nil
	}
	want := sidecarManifest{DisplayName: "cross-ping", Description: sidecarDescription, Command: binary,
		Args: []string{SidecarCommand}, RestartPolicy: "on-failure", Env: map[string]string{}}
	for _, k := range []string{"CROSS_PING_HOME", "CROSS_PING_STATE_DIR"} {
		if v := os.Getenv(k); v != "" {
			want.Env[k] = v
		}
	}
	err = manifest.edit(func(o *orderedObject) error {
		set := func(key string, v any) {
			if value := raw(v); !sameJSON(o.get(key), value) {
				o.set(key, value)
			}
		}
		set("display_name", want.DisplayName)
		set("description", want.Description)
		set("command", want.Command)
		set("args", want.Args)
		set("restart_policy", want.RestartPolicy)
		if len(want.Env) == 0 {
			o.set("env", nil)
		} else {
			set("env", want.Env)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return []*configFile{manifest, config}, nil
}
