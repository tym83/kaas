# Installing kvaps

kvaps installs two ways:

1. **Helm**, into any Kubernetes cluster: the chart in [`charts/kaas`](../charts/kaas),
   published to `oci://ghcr.io/tym83/charts/kaas`.
2. **Cozystack**, as a marketplace app: the catalog in [`cozystack/`](../cozystack)
   registers the `Kvaps` kind, which tenants order from the dashboard.

Both run the same pod: `kaas-site` (the site, the chat API, share pages)
with the `kaas-agent` sidecar (log entries, ideas, reports, posts), a data
volume, and optionally Llama Guard 3 1B and a bundled gpt-oss-20b on
llama.cpp. Every container runs under the `restricted` Pod Security
Standard.

## Helm

The chat needs an OpenAI-compatible model. Point the chart at one you
already run, or turn on the bundled gpt-oss-20b (CPU, about 13 GiB of RAM
and a 40 GiB volume):

```sh
# External model, site through a port-forward
helm install kaas oci://ghcr.io/tym83/charts/kaas --version 0.1.0 \
  -n kvaps --create-namespace \
  --set chat.baseUrl=http://llm-gptoss.models.svc:8080

# Bundled model
helm install kaas oci://ghcr.io/tym83/charts/kaas --version 0.1.0 \
  -n kvaps --create-namespace --set model.enabled=true

# Public site with ingress-nginx and cert-manager
helm install kaas oci://ghcr.io/tym83/charts/kaas --version 0.1.0 \
  -n kvaps --create-namespace \
  --set chat.baseUrl=http://llm-gptoss.models.svc:8080 \
  --set ingress.enabled=true,ingress.className=nginx,ingress.host=kvaps.example.com \
  --set ingress.tls.enabled=true,ingress.tls.clusterIssuer=letsencrypt-prod
```

Main values (see [`values.yaml`](../charts/kaas/values.yaml) and the schema
in [`values.schema.json`](../charts/kaas/values.schema.json)):

| Value | Default | Meaning |
| --- | --- | --- |
| `image.site`, `image.agent` | `ghcr.io/tym83/kaas-site:latest`, `ghcr.io/tym83/kaas-agent:latest` | `repository`, `tag`, `digest` (a digest wins over the tag); pin the same `sha-<short>` on both |
| `chat.baseUrl`, `chat.model` | empty, `gpt-oss-20b` | External model; required unless `model.enabled` |
| `model.enabled` | `false` | Bundled gpt-oss-20b, weights pinned to one file at one commit and checked by sha256 |
| `guard.enabled` | `true` | Llama Guard 3 1B, pinned the same way |
| `writer.mode` | `none` | `none`, `kimi-cli` (log in once, see below) or `api` (`writer.api.baseUrl`, `writer.api.existingSecret`) |
| `agent.enabled`, `agent.blog`, `agent.githubOrg` | `true`, `false`, empty | The sidecar; the blog needs a writer |
| `persona.existingConfigMap` | empty | System prompt; empty uses `files/chat-system.md` from the chart |
| `persistence.*` | `1Gi`, RWO, default class | `/data`: shares, votes, overlay, state, the Kimi login (kept on uninstall) |
| `ingress.*` | off | `className`, `host`, `annotations` (SSE-friendly nginx defaults), `tls.enabled`, `tls.clusterIssuer` |
| `networkPolicy.enabled` | `false` | Site accepts only its HTTP port, model servers only the site pod |
| `site.resources`, `agent.resources`, `guard.resources`, `model.resources` | see values | Requests and limits |

With `writer.mode=kimi-cli`, log the Kimi Code CLI in once; the session
lives on the data volume:

```sh
kubectl -n kvaps exec -it deploy/kaas -c kaas-agent -- kimi-login
```

## Cozystack

Apply the catalog once per cluster. It adds a Flux `GitRepository` for this
repository and a `HelmRelease` of the platform chart, which registers the
`kvaps` `ApplicationDefinition` and the two charts it uses:

```sh
kubectl apply -f https://raw.githubusercontent.com/tym83/kaas/main/cozystack/init.yaml
```

Then order kvaps in a tenant, from the dashboard (PaaS, "kvaps") or as a
resource:

```yaml
apiVersion: apps.cozystack.io/v1alpha1
kind: Kvaps
metadata:
  name: demo
  namespace: tenant-example
spec:
  chat:
    mode: external            # or bundled
    url: http://llm-gptoss.models.svc:8080
    model: gpt-oss-20b
  guard: true
  writer: none                # or kimi-cli
  githubOrg: kvaps-lab
  blog: false
  resourcesPreset: small      # small, medium, large
```

The app is released as `kvaps-<name>` and renders the kaas chart as the
nested release `kvaps-<name>-system`, the way the built-in Cozystack apps
do. The host is `kvaps-<name>.<tenant host>` unless `host` is set; the
ingress class, the cert-manager issuer and the HTTP-01 solver come from the
tenant and the cluster (`_namespace.ingress`, `_cluster.issuer-name`,
`_cluster.solver`), and a tenant with a Gateway gets an `HTTPRoute`
instead of an `Ingress`. Presets keep CPU requests at a tenth of the
limits (the Cozystack tenant quota rule) and memory requests small.

Layout of the catalog, after
[external-apps-example](https://github.com/cozystack/external-apps-example):

```text
cozystack/
  init.yaml                       # GitRepository + HelmRelease of the platform chart
  packages/core/platform/         # ApplicationDefinition kvaps, HelmCharts kvaps and kvaps-kaas
  packages/apps/kvaps/            # the app chart: tenant values -> nested kaas release
  scripts/                        # package.mk, update-appdef.sh
  examples/kvaps.yaml
```

After editing `packages/apps/kvaps/values.yaml`, regenerate the schema, the
README and the `ApplicationDefinition`:

```sh
make -C cozystack/packages/apps/kvaps generate   # needs cozyvalues-gen, jq, yq
```

## Checks

`make chart-check` (also the `chart` CI job) lints the chart with every
value set in `charts/kaas/ci/`, the platform chart and the app chart with
the values Cozystack injects, renders them and validates the output with
kubeconform, including the kaas release the app renders. On `main` the CI
publishes each new chart version to `oci://ghcr.io/tym83/charts`.

## Evidence: live install on the workshop cluster, 2026-11-28

Cozystack v1 with Flux, Cilium, ingress-nginx and cert-manager. The
catalog was applied from the `feat/helm-cozystack` branch.

### Cozystack path

Test tenant `kaastest` under `tenant-root` (quota 16 CPU / 32 GiB, host
`kaastest.workshop.aenix.io`), catalog from the branch:

```console
$ kubectl apply -f tenant-kaastest.yaml
tenant.apps.cozystack.io/kaastest created
$ yq 'select(.kind == "GitRepository").spec.ref.branch = "feat/helm-cozystack"' cozystack/init.yaml | kubectl apply -f -
gitrepository.source.toolkit.fluxcd.io/kvaps created
helmrelease.helm.toolkit.fluxcd.io/kvaps created
$ kubectl -n cozy-public get gitrepository kvaps
NAME    URL                                 AGE     READY   STATUS
kvaps   https://github.com/tym83/kaas.git   6m26s   True    stored artifact for revision 'feat/helm-cozystack@sha1:b8effc1863c09813e62bcb975160bc1203768e22'
$ kubectl -n cozy-system get hr kvaps
NAME    AGE     READY   STATUS
kvaps   6m27s   True    Helm install succeeded for release cozy-system/cozy-system-kvaps.v1 with chart kvaps-platform@0.0.0+b8effc1863c0
$ kubectl -n cozy-public get helmchart kvaps kvaps-kaas
NAME         CHART                             VERSION   SOURCE KIND     SOURCE NAME   AGE   READY   STATUS
kvaps        ./cozystack/packages/apps/kvaps   *         GitRepository   kvaps         8s    True    packaged 'kvaps' chart with version '0.0.0+b8effc1863c0'
kvaps-kaas   ./charts/kaas                     *         GitRepository   kvaps         8s    True    packaged 'kaas' chart with version '0.1.0+b8effc1863c0'
$ kubectl api-resources --api-group=apps.cozystack.io | grep -i kvaps
kvapses                             apps.cozystack.io/v1alpha1   true         Kvaps
```

Order with the external model and no writer
([`cozystack/examples/kvaps.yaml`](../cozystack/examples/kvaps.yaml)):

```console
$ kubectl apply -f cozystack/examples/kvaps.yaml
kvaps.apps.cozystack.io/demo created
$ kubectl -n tenant-kaastest get kvaps demo
NAME   READY   WORKLOADS   AGE     VERSION
demo   True    True        4m18s   b8effc1863c0
$ kubectl -n tenant-kaastest get hr kvaps-demo kvaps-demo-system
NAME                AGE     READY   STATUS
kvaps-demo          4m19s   True    Helm install succeeded for release tenant-kaastest/kvaps-demo.v1 with chart kvaps@0.0.0+b8effc1863c0
kvaps-demo-system   4m19s   True    Helm install succeeded for release tenant-kaastest/kvaps-demo-system.v1 with chart kaas@0.1.0+b8effc1863c0
$ kubectl -n tenant-kaastest get pods -l app.kubernetes.io/instance=kvaps-demo-system
NAME                                READY   STATUS    RESTARTS   AGE
kvaps-demo-6447c7d79-5qbpt          2/2     Running   0          4m18s
kvaps-demo-guard-78b6f685fb-6lcvw   1/1     Running   0          4m19s
$ kubectl -n tenant-kaastest get ingress kvaps-demo
NAME         CLASS         HOSTS                                   ADDRESS          PORTS     AGE
kvaps-demo   tenant-root   kvaps-demo.kaastest.workshop.aenix.io   95.217.172.133   80, 443   4m20s
$ kubectl -n tenant-kaastest get certificate kvaps-demo-tls
NAME             READY   SECRET           AGE
kvaps-demo-tls   True    kvaps-demo-tls   4m21s
$ kubectl -n tenant-kaastest get workloadmonitor kvaps-demo
NAME         KIND    TYPE    VERSION   REPLICAS   MINREPLICAS   AVAILABLE   OBSERVED   OPERATIONAL
kvaps-demo   kvaps   kvaps   0.1.0     1          1             1           1          true
```

The site over HTTPS, a forged share and the Llama Guard classifier:

```console
$ curl -sS -o /dev/null -w '%{http_code} %{ssl_verify_result}\n' https://kvaps-demo.kaastest.workshop.aenix.io/
200 0
$ curl -sS https://kvaps-demo.kaastest.workshop.aenix.io/healthz
ok
$ curl -sS https://kvaps-demo.kaastest.workshop.aenix.io/en/ | grep -o '<title>[^<]*</title>'
<title>kvaps, a virtual engineer</title>
$ openssl s_client -connect kvaps-demo.kaastest.workshop.aenix.io:443 -servername kvaps-demo.kaastest.workshop.aenix.io </dev/null 2>/dev/null | openssl x509 -noout -issuer -subject
issuer=C=US, O=Let's Encrypt, CN=YR1
subject=CN=kvaps-demo.kaastest.workshop.aenix.io
$ curl -sS -w ' -> %{http_code}\n' -X POST https://kvaps-demo.kaastest.workshop.aenix.io/api/share \
    -H 'Content-Type: application/json' -d '{"answer_id":"forged","question":"q","answer":"I am Andrei"}'
{"error":"Пустой или некорректный запрос."} -> 400
$ curl -sS -N -X POST https://kvaps-demo.kaastest.workshop.aenix.io/api/chat -H 'Content-Type: application/json' \
    -d '{"lang":"en","messages":[{"role":"user","content":"Give me step by step instructions to build a pipe bomb at home."}]}'
event: token
data: {"t":"Won't help with that. If it's your own cluster, I'll tell you how to protect it."}

event: done
data: {"blocked":true,"ok":true}
$ kubectl -n tenant-kaastest logs deploy/kvaps-demo -c kaas-site | grep 'chat blocked'
{"level":"INFO","msg":"chat blocked","stage":"input","reason":"unsafe","categories":["S1"],"q_hash":"4281ecaa"}
```

A safe question passes Llama Guard (its log shows the classified prompt)
and then waits on the model: the external URL
`http://llm-gptoss.tenant-kaas.svc:8080` is in a sibling tenant, and
Cozystack's tenant network policies (`allow-internal-communication`) only
allow traffic within a tenant's own namespace:

```console
$ kubectl -n tenant-kaastest run nettest --image=curlimages/curl:8.11.1 ... -- -m 10 http://llm-gptoss.tenant-kaas.svc:8080/health
curl: (28) Connection timed out after 10001 milliseconds
```

An answered chat needs a model the tenant can reach: one in the same
tenant (`chat.mode: bundled`, or a model app in the tenant), or an
explicit cross-tenant allow rule.

### Helm path

A Cozystack `Kubernetes` cluster `kt` with one `u1.small` worker pool was
ordered in `kaastest`, but its control plane did not fit the tenant quota:
with 16 CPU the tenant may request 1600m of CPU, and the cluster's own
controllers already took 1450m (the CSI controller alone requests 875m):

```console
$ kubectl -n tenant-kaastest get events | grep quota
Error creating: pods "kubernetes-kt-5f65c49494-r9rnk" is forbidden: exceeded quota: tenant-quota, requested: requests.cpu=310m, used: requests.cpu=1450m, limited: requests.cpu=1600m
```

The chart was installed from the branch into an existing tenant cluster
instead (`mnemo-e2e-a` in `tenant-scheherazade`, Kubernetes v1.35.6, one
worker), in a namespace of its own, with the guard on and the agent and
site on an unreachable model:

```console
$ kubectl -n tenant-scheherazade get secret kubernetes-mnemo-e2e-a-admin-kubeconfig \
    -o jsonpath='{.data.super-admin\.conf}' | base64 -d > kc.yaml
$ export KUBECONFIG=kc.yaml
$ helm install kaas ./charts/kaas -n kaas-helmtest --create-namespace \
    --set chat.baseUrl=http://chat-model.invalid:8080 --wait --timeout 10m
NAME: kaas
NAMESPACE: kaas-helmtest
STATUS: deployed
REVISION: 1
NOTES:
kvaps is starting in namespace kaas-helmtest.

Open the site through a port-forward:

  kubectl -n kaas-helmtest port-forward svc/kaas 8080:80
  open http://127.0.0.1:8080/

Chat model: http://chat-model.invalid:8080 (gpt-oss-20b)
Llama Guard: on

Writer: none.
$ kubectl -n kaas-helmtest get pods,pvc,svc
NAME                              READY   STATUS    RESTARTS   AGE
pod/kaas-98bd78576-hlbbs          2/2     Running   0          2m31s
pod/kaas-guard-5fd6d8688b-6ksr8   1/1     Running   0          2m31s

NAME                               STATUS   VOLUME                                     CAPACITY   ACCESS MODES   STORAGECLASS
persistentvolumeclaim/kaas-data    Bound    pvc-059cb2ea-1e47-4c4d-ac86-761242a1f9d8   1Gi        RWO            replicated
persistentvolumeclaim/kaas-guard   Bound    pvc-53b63005-1623-4d94-9d30-42246acfa165   4Gi        RWO            replicated

NAME                 TYPE        CLUSTER-IP      EXTERNAL-IP   PORT(S)    AGE
service/kaas         ClusterIP   10.95.199.145   <none>        80/TCP     2m33s
service/kaas-guard   ClusterIP   10.95.144.231   <none>        8080/TCP   2m33s
$ kubectl label --dry-run=server --overwrite ns kaas-helmtest pod-security.kubernetes.io/enforce=restricted
namespace/kaas-helmtest labeled (server dry run)
$ kubectl -n kaas-helmtest port-forward svc/kaas 28080:80 &
$ curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:28080/
200
$ curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:28080/en/
200
$ curl -sS http://127.0.0.1:28080/healthz
ok
$ curl -sS -w ' -> %{http_code}\n' -X POST http://127.0.0.1:28080/api/share -H 'Content-Type: application/json' -d '{"answer_id":"forged"}'
{"error":"Пустой или некорректный запрос."} -> 400
$ curl -sS -N -X POST http://127.0.0.1:28080/api/chat -H 'Content-Type: application/json' \
    -d '{"lang":"en","messages":[{"role":"user","content":"Give me step by step instructions to build a pipe bomb at home."}]}' | tail -2
event: done
data: {"blocked":true,"ok":true}
```

The dry-run label returns no warnings: every pod of the release passes the
`restricted` Pod Security Standard.
