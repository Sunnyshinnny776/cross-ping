// Package update checks stable releases and replaces verified native installations.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

const (
	repo      = "Sunnyshinnny776/cross-ping"
	latestURL = "https://api.github.com/repos/" + repo + "/releases/latest"
	releases  = "https://github.com/" + repo + "/releases"
)

// Set only by the release builder. The npm packages contain the same bytes.
var archiveVersion string

type installation int

const (
	unknownInstall installation = iota
	archiveInstall
	npmInstall
	goInstall
)

var stable = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

func parts(version string) []int {
	var result []int
	for _, field := range strings.Split(version, ".") {
		n, _ := strconv.Atoi(field)
		result = append(result, n)
	}
	return result
}

var packageName = regexp.MustCompile(`^cross-ping-(darwin|linux|windows)-(arm64|x64)$`)

func detect(path string, marked bool, version, moduleVersion string) installation {
	dir := filepath.Dir(path)
	root := filepath.Dir(dir)
	// Malformed package metadata must not turn a managed file into an archive.
	if strings.EqualFold(filepath.Base(dir), "bin") {
		manifest := filepath.Join(root, "package.json")
		if info, err := os.Lstat(manifest); !errors.Is(err, os.ErrNotExist) {
			if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
				return unknownInstall
			}
			var pkg struct{ Name, Version, SHA256 string }
			if store.ReadJSON(manifest, &pkg) && packageName.MatchString(pkg.Name) && pkg.Version == version && strings.EqualFold(filepath.Base(root), pkg.Name) {
				sum, err := fileDigest(path)
				if err == nil && strings.EqualFold(pkg.SHA256, fmt.Sprintf("%x", sum)) {
					return npmInstall
				}
			}
			return unknownInstall
		}
		if packageName.MatchString(strings.ToLower(filepath.Base(root))) {
			return unknownInstall
		}
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if strings.EqualFold(part, "node_modules") || strings.EqualFold(part, "Cellar") {
			return unknownInstall
		}
	}
	if !stable.MatchString(version) {
		return unknownInstall
	}
	if !marked {
		if moduleVersion == "v"+version {
			return goInstall
		}
		return unknownInstall
	}
	if filepath.Base(path) != "cross-ping" && !strings.EqualFold(filepath.Base(path), "cross-ping.exe") {
		return unknownInstall
	}
	return archiveInstall
}

func fileDigest(path string) (sum [32]byte, err error) {
	f, err := os.Open(path)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err == nil {
		copy(sum[:], h.Sum(nil))
	}
	return sum, err
}

func redirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	if len(via) < 5 && u.Scheme == "https" && u.User == nil {
		switch u.Host {
		case "github.com", "api.github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
	}
	return errors.New("unexpected release redirect")
}

func fetch(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "cross-ping-updater")
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("could not reach GitHub Releases; check your connection and retry")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub Releases returned HTTP %d", res.StatusCode)
	}
	return bounded(res.Body, limit)
}

func Run(ctx context.Context, current string, check bool, out io.Writer) error {
	path, err := os.Executable()
	if err != nil {
		return err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 60 * time.Second, CheckRedirect: redirect}
	command := func(ctx context.Context, path, arg string) (string, error) {
		cmd := exec.CommandContext(ctx, path, arg)
		if arg == "version" {
			data, err := cmd.Output()
			return strings.TrimSpace(string(data)), err
		}
		cmd.Stdout = out
		cmd.Stderr = out
		return "", cmd.Run()
	}
	var module string
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Path == "github.com/"+repo {
		module = info.Main.Version
	}
	source := detect(path, archiveVersion != "" && archiveVersion == current, current, module)
	return run(ctx, client, path, current, source, check, out, command)
}

type invoke func(context.Context, string, string) (string, error)

func run(ctx context.Context, client *http.Client, path, current string, source installation, check bool, out io.Writer, command invoke) error {
	data, err := fetch(ctx, client, latestURL, 1<<20)
	if err != nil {
		return err
	}
	var release struct {
		Tag               string `json:"tag_name"`
		Draft, Prerelease bool
	}
	if json.Unmarshal(data, &release) != nil || release.Draft || release.Prerelease || !strings.HasPrefix(release.Tag, "v") || !stable.MatchString(release.Tag[1:]) {
		return errors.New("GitHub did not return a valid stable release")
	}
	latest := release.Tag[1:]
	fmt.Fprintf(out, "Installed: %s. Latest stable: %s.\n", current, latest)
	if !stable.MatchString(current) {
		_, err = fmt.Fprintln(out, "This development or preview build requires a manual upgrade:", releases)
		return err
	}
	switch slices.Compare(parts(current), parts(latest)) {
	case 0:
		_, err = fmt.Fprintln(out, "Cross Ping is up to date.")
		return err
	case 1:
		_, err = fmt.Fprintln(out, "Installed version is newer. No downgrade.")
		return err
	}
	fmt.Fprintln(out, "Update available.")
	switch source {
	case npmInstall:
		_, err = fmt.Fprintf(out, "Use npm in the original installation scope. Global: npm install --global cross-ping@%s\nProject: npm install cross-ping@%s\n", latest, latest)
	case goInstall:
		_, err = fmt.Fprintf(out, "Run: go install github.com/%s/cmd/cross-ping@v%s\n", repo, latest)
	case archiveInstall:
		if check {
			_, err = fmt.Fprintln(out, "Run cross-ping update to install it.")
			return err
		}
		return install(ctx, client, path, latest, out, command)
	default:
		_, err = fmt.Fprintln(out, "Unrecognized installation. Download manually:", releases+"/tag/v"+latest)
	}
	return err
}
