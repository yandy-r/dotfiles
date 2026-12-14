# Installer Scripts Reference

Comprehensive collection of installer scripts for cloud tools, CLI utilities, and development tools with official installation methods.

## Table of Contents

- [AWS Tools](#aws-tools)
- [Azure CLI](#azure-cli)
- [IaC, Container and Kubernetes CLIs](#iac-container-and-kubernetes-clis)
- [Manual Installers](#manual-installers)
- [Common Features](#common-features)

---

## AWS Tools

**Script:** `install-aws-tools.sh`

Install AWS CLI tools using official AWS installation methods.

### Tools Included

| Tool      | Description    | Source                       |
| --------- | -------------- | ---------------------------- |
| `aws`     | AWS CLI v2     | Official AWS installer       |
| `sam`     | AWS SAM CLI    | Official AWS installer       |
| `ecs-cli` | Amazon ECS CLI | Official AWS S3 distribution |

### Usage

```bash
# Install all AWS tools
./bin/install-aws-tools.sh

# Install specific tools
./bin/install-aws-tools.sh aws sam

# Check versions
./bin/install-aws-tools.sh --check

# Preview installation
./bin/install-aws-tools.sh --dry-run

# Custom installation directory
./bin/install-aws-tools.sh --dir ~/.local/bin
```

### Installation Methods

- **AWS CLI v2:** Official installer packages
  - macOS: PKG installer (arm64 and x86_64)
  - Linux: Bundled installer (x86_64 and aarch64)
- **SAM CLI:** Official AWS installer
  - macOS: PKG installer (arm64 and x86_64)
  - Linux: Bundled installer (x86_64 and arm64)
- **ECS CLI:** Binary from official AWS S3 distribution (`amazon-ecs-cli.s3.amazonaws.com`)

### Notes

- AWS CLI v2 includes auto-completion
- SAM CLI symlinks to the configured install directory on Linux and `/usr/local/bin` on macOS
- ECS CLI: macOS is amd64-only (Rosetta 2 on Apple Silicon); Linux supports amd64 and arm64

---

## Azure CLI

**Script:** `install-azure-cli.sh`

Install Azure CLI using Microsoft's official installation method.

### Tools Included

| Tool | Description | Source                        |
| ---- | ----------- | ----------------------------- |
| `az` | Azure CLI   | Official Microsoft repository |

### Usage

```bash
# Install Azure CLI
./bin/install-azure-cli.sh

# Check version
./bin/install-azure-cli.sh --check

# Preview installation
./bin/install-azure-cli.sh --dry-run
```

### Installation Methods

- **Debian/Ubuntu:** Microsoft APT repository (official script)
- **Arch Linux:** AUR package (yay/paru) or community repo
- **RHEL/Fedora/CentOS:** Microsoft Yum repository
- **macOS:** Homebrew
- **Fallback:** pip3 install

### Notes

- Uses Microsoft's official installation script on Debian/Ubuntu
- Automatically configures Microsoft's package repositories
- Supports all major Linux distributions
- Includes shell completion for bash and zsh

---

## IaC, Container and Kubernetes CLIs

These no longer have installer scripts. They are exact-version `tool = "mise"`
toolchain packages in `manifest/packages.toml`, installed from upstream's
release artifacts through mise's aqua backend, which verifies the checksums
and attestations the aqua registry declares for each tool (dotf pins no hash itself):

| Tool        | Intent  | mise id                              |
| ----------- | ------- | ------------------------------------ |
| `terraform` | `cloud` | `aqua:hashicorp/terraform`           |
| `tflint`    | `cloud` | `aqua:terraform-linters/tflint`      |
| `skaffold`  | `cloud` | `aqua:GoogleContainerTools/skaffold` |
| `hadolint`  | `cloud` | `aqua:hadolint/hadolint`             |
| `kubectl`   | `k8s`   | `aqua:kubernetes/kubernetes/kubectl` |
| `helm`      | `k8s`   | `aqua:helm/helm`                     |
| `k9s`       | `k8s`   | `aqua:derailed/k9s`                  |

```bash
dotf install --intent cloud                   # or --intent k8s
dotf install --only terraform --only tflint   # specific tools
dotf status | grep -E 'package=(kubectl|helm|k9s) '   # state=current|outdated
dotf install --update --only helm             # move to the manifest's pinned version
```

A copy already on PATH from another source (the HashiCorp apt repo, Homebrew,
pacman, or the retired installer scripts' `/usr/local/bin` binaries) satisfies
the probe, so a plain `dotf install` leaves it alone and `dotf status` reports
`state=unknown`. `dotf install --update --only <tool>` installs the pinned mise
copy, but it only takes effect where the mise shims directory comes first on PATH
(the repo's shell config prepends it). Check with `command -v <tool>`, and remove
the old copy to avoid running two versions.

---

## Manual Installers

These installers are not in the manifest, so `dotf apply` never runs them. Run
them by hand when you need them.

| Script                 | What it installs                                               | Notes                                                                                     |
| ---------------------- | -------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| `install-arch-pkgs.sh` | Arch packages, plus the Hyprland desktop set with `--hyprland` | See the main README's Hyprland section.                                                   |
| `install-brew.sh`      | Homebrew and its formulae and casks                            | `dotf` installs Homebrew itself where the manifest needs it; this is the standalone path. |
| `install-tailscale.sh` | Tailscale: official install script on Linux, Homebrew on macOS | Supports `--dry-run` and `--skip-post`. A manifest entry is tracked separately.           |

---

## Common Features

All installer scripts share these features:

### ✅ Check Mode

Check installed versions without installing:

```bash
./bin/install-aws-tools.sh --check
./bin/install-azure-cli.sh --check
./bin/install-1password-cli.sh --check
```

### ✅ Dry Run Mode

Preview what would be done without making changes:

```bash
./bin/install-aws-tools.sh --dry-run
./bin/install-azure-cli.sh --dry-run
```

### ✅ Selective Installation

Install only specific tools:

```bash
./bin/install-aws-tools.sh aws sam          # Only AWS CLI and SAM
```

### ✅ Custom Installation Directory

Specify where to install binaries:

```bash
./bin/install-aws-tools.sh --dir ~/.local/bin
```

### ✅ Multiple Architecture Support

- **x86_64** / amd64
- **aarch64** / arm64
- Automatic detection using `common/platform.sh`

### ✅ Platform Support

- **macOS:** arm64 (Apple Silicon) and x86_64 (Intel)
- **Linux:** All major distributions
  - Debian/Ubuntu
  - RHEL/Fedora/CentOS/Rocky/Alma
  - Arch/Manjaro
- **WSL:** Supported via Linux detection

### ✅ Error Handling

- Set `-euo pipefail` for strict error checking
- Validates downloads and checksums where available
- Verifies binaries work after installation
- Cleanup of temporary files on failure

### ✅ Colored Output

Consistent color-coded status messages:

- 🔵 **BLUE** - Info messages
- 🟢 **GREEN** - Success messages
- 🟡 **YELLOW** - Warnings
- 🔴 **RED** - Errors
- 🔷 **CYAN** - Headers

### ✅ Official Sources Only

All tools installed from official sources:

- Official vendor repositories (AWS, Microsoft, HashiCorp)
- Official GitHub releases (verified organizations)
- Official installation scripts
- No third-party mirrors or unofficial sources

---

## Installation Best Practices

### Before Installing

1. **Check prerequisites:**

   ```bash
   # Verify platform detection
   source common/platform.sh && echo "$DOTFILES_OS $DOTFILES_ARCH"
   ```

2. **Use dry-run first:**

   ```bash
   ./bin/install-aws-tools.sh --dry-run
   ```

3. **Check existing installations:**

   ```bash
   ./bin/install-aws-tools.sh --check
   ```

### Installation Preferences

Scripts prefer installation methods in this order:

1. **System package manager** (apt, yum, pacman)
   - Integrates with system updates
   - Handles dependencies automatically

2. **Official repositories** (HashiCorp, Microsoft)
   - Receives updates via package manager
   - GPG verified packages

3. **Homebrew** (macOS and Linux)
   - Consistent experience across platforms
   - Easy updates with `brew upgrade`

4. **pip3** (Python tools)
   - For Python-based CLI tools
   - Installs to `~/.local/bin`

5. **Binary releases** (GitHub)
   - Fallback for unsupported distributions
   - Always uses latest stable version

### Security Considerations

- ✅ All downloads use HTTPS
- ✅ GPG keys verified where available
- ✅ Binaries tested after installation
- ✅ Official sources only
- ✅ Version verification via API
- ⚠️ Manual checksum verification not yet implemented (future enhancement)

### Troubleshooting

#### Tool not in PATH

```bash
# Add to your shell config (.zshrc or .bashrc)
export PATH="$HOME/.local/bin:$PATH"
export PATH="/usr/local/bin:$PATH"
```

#### Download fails

```bash
# Check internet connection
curl -I https://github.com

# Check GitHub API rate limits
curl -H "Accept: application/vnd.github.v3+json" https://api.github.com/rate_limit
```

#### Binary doesn't work

```bash
# Check architecture
uname -m

# Verify binary
file $(which tool-name)

# Try reinstalling
./bin/install-tool.sh --dry-run tool-name
```

---

## Related Documentation

- **Platform Detection:** `common/platform.sh` - OS and architecture detection
- **Tool Detection:** `common/tools.sh` - Comprehensive tool management
- **Bootstrap:** `bootstrap.sh` - Initial system setup

---

## Future Enhancements

Planned improvements for installer scripts:

- [ ] Checksum verification for all downloads
- [ ] Version pinning support
- [ ] Parallel installation of multiple tools
- [ ] Installation progress indicators
- [ ] Automatic updates via scheduled job
- [ ] Rollback to previous versions
- [ ] Tool configuration management
- [ ] Integration with dotfiles bootstrap

---

## Contributing

When adding new installer scripts:

1. **Follow the template** from existing scripts
2. **Use official sources** only
3. **Support multiple architectures** (x86_64, arm64)
4. **Include dry-run mode** for testing
5. **Add error handling** with proper cleanup
6. **Document in this file** with usage examples
7. **Test on multiple platforms** before committing

---

## Support

For issues or questions:

1. Check script help: `./bin/script-name.sh --help`
2. Use dry-run mode: `./bin/script-name.sh --dry-run`
3. Review this documentation
4. Check individual tool documentation
5. Verify platform support in `common/platform.sh`
