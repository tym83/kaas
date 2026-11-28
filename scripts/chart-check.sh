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

# Cozystack catalog: the platform chart, then the app chart with the values
# Cozystack injects (_namespace, _cluster) and the kaas release it renders.
catalog="$ROOT/cozystack/packages"
echo "== cozystack platform"
helm lint --strict "$catalog/core/platform"
helm template kvaps "$catalog/core/platform" -n cozy-system > "$OUT/platform.yaml"
conform -ignore-missing-schemas "$OUT/platform.yaml"

cat > "$OUT/tenant.yaml" <<'VALUES'
_namespace: {host: tenant.example.com, ingress: tenant-root, gateway: ""}
_cluster: {issuer-name: letsencrypt-prod}
VALUES
yq -o=yaml '.spec' "$ROOT/cozystack/examples/kvaps.yaml" > "$OUT/example.yaml"
for set in "" "chat.mode=bundled,resourcesPreset=large,storageClass=replicated,writer=kimi-cli,blog=true" "_namespace.gateway=tenant-root"; do
  echo "== cozystack app kvaps ${set:-example}"
  helm lint --strict "$catalog/apps/kvaps" -n tenant-demo -f "$OUT/tenant.yaml" -f "$OUT/example.yaml" ${set:+--set "$set"}
  helm template kvaps-demo "$catalog/apps/kvaps" -n tenant-demo -f "$OUT/tenant.yaml" -f "$OUT/example.yaml" ${set:+--set "$set"} > "$OUT/app.yaml"
  conform -ignore-missing-schemas "$OUT/app.yaml"
  yq 'select(.kind == "HelmRelease") | .spec.values' "$OUT/app.yaml" > "$OUT/app-values.yaml"
  helm template kvaps-demo-system "$chart" -n tenant-demo -f "$OUT/app-values.yaml" > "$OUT/app-kaas.yaml"
  conform "$OUT/app-kaas.yaml"
done
