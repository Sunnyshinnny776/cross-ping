package proc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestWindowsNpmCodexPaths(t *testing.T) {
	e := testenv.New(t)
	const (
		modules = "node_modules/"
		pkg     = modules + "@openai/codex/"
		x64     = "@openai/codex-win32-x64/vendor/x86_64-pc-windows-msvc/bin/codex.exe"
		arm     = "@openai/codex-win32-arm64/vendor/aarch64-pc-windows-msvc/bin/codex.exe"
		nested  = pkg + modules + x64
		hoisted = modules + x64
		bundled = pkg + "vendor/x86_64-pc-windows-msvc/bin/codex.exe"
		legacy  = pkg + "vendor/x86_64-pc-windows-msvc/codex/codex.exe"
	)
	for _, tc := range []struct {
		name, arch, pathDir, packageName string
		files                            []string
		want                             string
	}{
		{"direct", "amd64", ".", "", []string{"codex.exe"}, "codex.exe"},
		{"native-first", "amd64", ".", "@openai/codex", []string{nested, "codex.exe"}, "codex.exe"},
		{"nested-before-hoisted", "amd64", ".", "@openai/codex", []string{"codex.cmd", nested, hoisted}, nested},
		{"hoisted-before-bundled", "amd64", ".", "@openai/codex", []string{hoisted, bundled}, hoisted},
		{"bundled", "amd64", ".", "@openai/codex", []string{bundled}, bundled},
		{"legacy", "amd64", ".", "@openai/codex", []string{legacy}, legacy},
		{"project-bin", "amd64", modules + ".bin", "@openai/codex", []string{modules + ".bin/codex.cmd", hoisted}, hoisted},
		{"arm-first", "arm64", ".", "@openai/codex", []string{nested, pkg + modules + arm}, pkg + modules + arm},
		{"x64-node-on-arm", "arm64", ".", "@openai/codex", []string{nested}, nested},
		{"wrong-architecture", "amd64", ".", "@openai/codex", []string{modules + arm}, ""},
		{"shim-without-native", "amd64", ".", "@openai/codex", []string{"codex.cmd", "codex.ps1"}, ""},
		{"foreign-package", "amd64", ".", "unrelated", []string{"codex.cmd", nested}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(e.Root, tc.name)
			write := func(name, contents string) {
				t.Helper()
				path := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				// These are inert data files. The resolver must not execute a shim.
				if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.packageName != "" {
				write(pkg+"package.json", `{"name":"`+tc.packageName+`"}`)
			}
			for _, p := range tc.files {
				write(p, "path fixture")
			}
			want := tc.want
			if want != "" {
				want = filepath.Join(root, filepath.FromSlash(want))
			}
			if got := windowsCodexInDir(filepath.Join(root, tc.pathDir), tc.arch); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}
