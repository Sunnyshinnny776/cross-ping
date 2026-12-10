package proc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Windows npm resolution uses only the layout of the installed package.
func windowsCodexInDir(dir, arch string) string {
	if dir == "" {
		return ""
	}

	if path := filepath.Join(dir, "codex.exe"); regularFile(path) {
		return path
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	modules := filepath.Join(dir, "node_modules") // npm global prefix
	if strings.EqualFold(filepath.Base(dir), ".bin") && strings.EqualFold(filepath.Base(filepath.Dir(dir)), "node_modules") {
		modules = filepath.Dir(dir) // project-local npm install
	}
	pkg := filepath.Join(modules, "@openai", "codex")
	manifest, err := os.ReadFile(filepath.Join(pkg, "package.json"))
	var metadata struct{ Name string }
	if err != nil || json.Unmarshal(manifest, &metadata) != nil || metadata.Name != "@openai/codex" {
		return ""
	}
	switch arch {
	case "amd64":
		return npmCodexBinary(pkg, modules, "x64", "x86_64-pc-windows-msvc")
	case "arm64":
		if native := npmCodexBinary(pkg, modules, "arm64", "aarch64-pc-windows-msvc"); native != "" {
			return native
		}
		// An existing x64 Node installation on Windows 11 Arm uses x64 packages.
		return npmCodexBinary(pkg, modules, "x64", "x86_64-pc-windows-msvc")
	default:
		return ""
	}
}

func npmCodexBinary(pkg, modules, arch, triple string) string {
	platformPackage := filepath.Join("@openai", "codex-win32-"+arch)
	for _, root := range []string{filepath.Join(pkg, "node_modules", platformPackage), filepath.Join(modules, platformPackage), pkg} {
		for _, name := range []string{"bin", "codex"} {
			path := filepath.Join(root, "vendor", triple, name, "codex.exe")
			if regularFile(path) {
				return path
			}
		}
	}
	return ""
}

func regularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}
