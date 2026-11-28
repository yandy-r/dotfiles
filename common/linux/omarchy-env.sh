# shellcheck shell=sh
# Omarchy: OMARCHY_PATH + PATH bootstrap (mise wrappers/shims, ~/.local/bin),
# mirroring Omarchy's stock ~/.bashrc. Sourced by bash/bashrc and zsh/zshrc,
# including non-interactive shells. No-op on hosts without Omarchy.
if [ -r /usr/share/omarchy/default/bash/env-bootstrap ]; then
	# shellcheck source=/dev/null
	. /usr/share/omarchy/default/bash/env-bootstrap
fi
