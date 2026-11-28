#!/bin/sh
# Lint the Helm chart and the Cozystack catalog charts, render them with
# every value set and validate the output with kubeconform.
# Needs helm, kubeconform; KUBE_VERSION defaults to 1.34.0.
set -eu
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
KUBE_VERSION="${KUBE_VERSION:-1.34.0}"
OUT="$(mktemp -d)"
trap 'rm -rf "$OUT"' EXIT

# The chart ships its own copy of the persona: Helm cannot read files
# outside the chart directory.
if ! cmp -s "$ROOT/persona/chat-system.md" "$ROOT/charts/kaas/files/chat-system.md"; then
  echo "charts/kaas/files/chat-system.md differs from persona/chat-system.md: run make chart-persona" >&2
  exit 1
fi

conform() {
  kubeconform -strict -summary -kubernetes-version "$KUBE_VERSION" \
    -schema-location default \
    -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
    "$@"
}

chart="$ROOT/charts/kaas"
for f in "$chart"/ci/*-values.yaml; do
  name="$(basename "$f" .yaml)"
  echo "== charts/kaas with $name"
  helm lint --strict "$chart" -f "$f"
  helm template kaas "$chart" -n kvaps -f "$f" > "$OUT/kaas-$name.yaml"
  conform "$OUT/kaas-$name.yaml"
done
