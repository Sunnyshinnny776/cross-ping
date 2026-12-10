# Building and checking the npm packages

Build the six release archives once, then use the same native files for npm. From the repository root, on macOS or Linux with Go, Node, npm, Python 3 and the release script's archive utilities installed, run:

```sh
work=$(mktemp -d)
scripts/build-release.sh 0.1.0 "$work/archives"
npm_config_offline=true npm_config_ignore_scripts=true npm_config_cache="$work/cache" \
  python3 npm/pack.py "$work/archives" "$work/packages"
python3 npm/verify-install.py "$work/packages"
```

If release archives already exist, pass their directory (including `SHA256SUMS`) to the packer. It checks the six digests and Go targets, stages the public metadata, and checks every packed file against its source. Use a new output directory. The seven resulting tarballs form one versioned set.

The verifier serves the tarballs from a temporary read-only loopback registry, seeds an isolated npm cache, then switches the registry off. It installs the main tarball with its matching native dependency into a fresh global prefix using `--offline` (via npm config) and `--ignore-scripts`. A fresh offline cache needs both the main and matching platform package. On macOS and Linux the verifier exercises registration, CLI send, native MCP pickup, relocation, and config restoration with temporary provider fixtures. It runs all seven publish dry-runs against the closed local registry.

Installing exposes `cross-ping` and `crossping`. Run `cross-ping enable` to register the native executable. If the installation moves, rerun `enable` at its new location. To remove an installation configured under a custom global npm prefix, run its `cross-ping disable` before `npm uninstall --global --prefix "$prefix" cross-ping`.
