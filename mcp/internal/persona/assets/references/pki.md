# PKI recovery: kubeadm and Talos

Map the trust chains before touching anything: who is the client, who is the
server, which CA signs which side. Recovery follows dependencies: etcd →
apiserver → controller-manager and scheduler → admin access → kubelets →
service account tokens → workloads.

Never print private keys or kubeconfigs. Back up the whole PKI directory
before any change; it is the only rollback.

## kubeadm

### Map

| CA | Signs |
|---|---|
| `pki/etcd/ca.crt` | etcd server and peer certs, `apiserver-etcd-client`, `etcd/healthcheck-client` |
| `pki/ca.crt` | apiserver serving cert, `apiserver-kubelet-client`, kubeconfigs (`admin.conf`, `super-admin.conf`, `controller-manager.conf`, `scheduler.conf`, `kubelet.conf`) |
| `pki/front-proxy-ca.crt` | `front-proxy-client` (aggregated APIs) |
| `pki/sa.key` / `sa.pub` | not a CA: the key pair that signs service account tokens |

All paths are under `/etc/kubernetes/`. CAs are valid for 10 years, leaf
certificates for 1 year by default.

### Read first

```bash
kubeadm certs check-expiration        # on each control plane node
openssl x509 -noout -subject -issuer -dates -in /etc/kubernetes/pki/apiserver.crt
```

On workers, kubelet client certs live in `/var/lib/kubelet/pki/`
(`kubelet-client-current.pem` points to the current one).

### Order

1. **Back up** `/etc/kubernetes/` and `/var/lib/kubelet/pki/` on every node.
2. **Leaf certificates, one control plane node at a time:**
   `kubeadm certs renew all` (or a single one, e.g. `kubeadm certs renew
   apiserver`). It reuses the existing CAs and also regenerates the embedded
   certs in the control plane kubeconfigs. It does not renew CAs and does not
   touch `sa.key`.
3. **Restart the control plane static pods** so they load the new files:
   move the manifests out of `/etc/kubernetes/manifests/`, wait until the
   containers are gone (`crictl ps`), move them back. Start with etcd, then
   kube-apiserver, kube-controller-manager, kube-scheduler.
4. **Admin access:** copy the renewed `admin.conf` to wherever admins use it.
5. **Kubelets:** with client certificate rotation (the kubeadm default) a
   kubelet renews its own client cert while the old one is still valid. If it
   already expired, follow the kubeadm troubleshooting procedure for the
   kubelet client certificate on that node (back up and replace `kubelet.conf`
   and the expired files, restart kubelet), then check the node becomes Ready.
6. **Do not regenerate `sa.key`/`sa.pub`** unless they leaked: every service
   account token in the cluster becomes invalid at once. If you must rotate,
   plan it as a separate change with restarts of every consumer.
7. **CA rotation** is a separate, multi-step, staged procedure (kubeadm docs
   "Manual rotation of CA certificates"); never do it as part of an expiry
   fix.

## Talos

### Map

- Talos API: `os` CA signs the talosctl client cert in `talosconfig`.
- Kubernetes: Talos holds the Kubernetes CA, etcd CA, aggregator CA and the
  service account key in machine config and issues the server-side
  certificates itself, renewing them automatically.
- Client credentials expire: `talosconfig` and the admin kubeconfig are valid
  for 1 year by default.

### Order

1. **Talos API access first.** If `talosconfig` expired, generate a new one
   from the cluster secrets bundle (the `secrets.yaml` from `talosctl gen
   secrets`, or one recovered from a control plane config with
   `talosctl gen secrets --from-controlplane-config`):
   `talosctl gen config <cluster> <endpoint> --with-secrets secrets.yaml
   --output-types talosconfig`. Store the secrets bundle like a CA key.
2. **Check etcd and the control plane** with the restored access:
   `talosctl --context <ctx> --nodes <cp> service`, `etcd status`.
3. **Admin kubeconfig:** `talosctl --context <ctx> --nodes <cp> kubeconfig`
   issues a fresh one. No files to copy from nodes.
4. **CA rotation:** `talosctl rotate-ca` rotates the Talos and/or Kubernetes
   API CAs gracefully; it is a planned change, not an incident step. It runs
   in dry-run mode by default; read that output before `--dry-run=false`.

## Verification after every step

- `kubectl --context <ctx> get --raw='/readyz?verbose'` against each apiserver.
- `kubectl --context <ctx> get nodes`: all Ready, no `x509` errors in kubelet
  logs.
- Controllers acquire their leases again; pods in `kube-system` restart
  cleanly; workloads using service account tokens can still talk to the API.
