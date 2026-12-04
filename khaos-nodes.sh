#!/usr/bin/env bash
# khaos-nodes.sh — khaos's old name: everything it did is khaos's now (bin/khaos, which
# 'make images' or 'make bin' builds; in a controller, /usr/local/bin/khaos). It runs
# khaos with the same arguments, until it goes (docs/adr/0002, step 8).
set -euo pipefail
self=$(dirname "$(readlink -f "$0")")
if [[ -x $self/bin/khaos ]]; then exec "$self/bin/khaos" "$@"; fi
if command -v khaos >/dev/null; then exec khaos "$@"; fi
echo "khaos: no $self/bin/khaos — build it: cd $self && make images (or make bin)" >&2
exit 1
