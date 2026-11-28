# etcd: quorum, membership, snapshot and restore

Read-only first. Every command below that changes state is marked
**destructive** and follows the safety ladder in `SKILL.md`.

## Facts to collect first

- etcd version on every member (behaviour differs between 3.4, 3.5 and 3.6).
- Member count and placement (zones, sites, witness). Quorum is
  `floor(n/2) + 1`: 3 members tolerate 1 failure, 5 tolerate 2. An even count
  adds no tolerance: 4 members still tolerate only 1.
- How etcd runs: kubeadm static pod (`kube-system/etcd-<node>`), Talos service
  (`talosctl service etcd`), or external systemd unit.
- RTT between members. Default `--heartbeat-interval` is 100 ms and
  `--election-timeout` 1000 ms; across sites they are often too tight.

## Reading the cluster

kubeadm layout (certificates are mounted into the etcd pod):

```bash
kubectl --context <ctx> -n kube-system exec etcd-<node> -c etcd -- etcdctl \
  --endpoints=https://127.0.0.1:2379 \
  --cacert=/etc/kubernetes/pki/etcd/ca.crt \
  --cert=/etc/kubernetes/pki/etcd/server.crt \
  --key=/etc/kubernetes/pki/etcd/server.key \
  endpoint status --cluster -w table
```

Same flags with `endpoint health --cluster -w table` and `member list -w table`.

Talos (no pod, use the Talos API):

```bash
talosctl --context <talos-ctx> --nodes <cp-ip> etcd members
talosctl --context <talos-ctx> --nodes <cp1>,<cp2>,<cp3> etcd status
talosctl --context <talos-ctx> --nodes <cp-ip> service etcd
```

## member list vs endpoint status

They answer different questions; compare them, do not trust one.

- `member list` is the **configured membership** the cluster agreed on through
  Raft: IDs, names, peer and client URLs, learner flag. In 3.6 it is
  linearizable by default and fails without quorum; `--consistency=s` returns
  the local member's view.
- `endpoint status` is **each endpoint's own runtime view**: its ID, version,
  DB size, whether it thinks it is leader, raft term, raft index, raft applied
  index, errors (alarms). With `--cluster` the endpoints are taken from the
  member list, so an unreachable member shows up as an error line.

Signatures:

- A member is in the list but its endpoint times out: the member is down or
  partitioned. Check the node and the network before touching membership.
- Endpoints disagree on who the leader is, or the raft term keeps growing:
  elections are churning. Look at RTT, disk fsync latency
  (`etcd_disk_wal_fsync_duration_seconds`) and CPU starvation.
- One endpoint's raft index lags far behind the others: slow disk or a member
  that is catching up from a snapshot.
- `ERRORS` shows `alarm:NOSPACE`: the backend hit `--quota-backend-bytes`
  (2 GiB by default). The cluster is read-only until you compact, defrag and
  disarm. Defrag one member at a time, it blocks that member while running.
- A member list entry with an empty name and `unstarted`: a member was added
  but never started (half-finished join). It counts towards quorum.

## PreVote and CheckQuorum

- **CheckQuorum** is always on in etcd server: a leader that does not hear from
  a quorum within the election timeout steps down. A leader isolated in a
  minority partition therefore stops accepting writes instead of silently
  serving stale data.
- **PreVote** (`--pre-vote`, default `true` since 3.5): before starting an
  election a node asks peers whether they would vote for it. A member that was
  partitioned away and comes back with a high term does not disrupt a healthy
  leader.
- What they do not solve: in a **partial partition** (A cannot reach B, both
  reach the witness) the leader may still see a quorum and stay leader while a
  follower cannot reach it. This is not a bug, it is how Raft works. Check which
  member every apiserver talks to and whether the leader sees everyone; moving
  leadership (`etcdctl move-leader <member-id>` or
  `talosctl etcd forfeit-leadership`) to the member that sees all others is the
  least destructive step.

## Quorum loss

Symptom: apiserver `/readyz` fails the etcd check, writes time out,
`endpoint health` reports failures on the majority.

Ladder, least destructive first:

1. **Bring the missing members back.** Most quorum losses are dead nodes or a
   network split, not lost data. Fix the node, disk or network, start etcd, wait.
2. **Replace one dead member while quorum still exists:** `member remove <id>`,
   then `member add` and start the new member with an empty data dir and
   `--initial-cluster-state=existing`. On Talos: `talosctl etcd remove-member`
   for a dead node, `talosctl etcd leave` for a live one. Never remove members
   when you are already below quorum: the removal itself needs quorum.
3. **Restore from snapshot** (destructive, see below) when the majority is gone
   for good.
4. **`--force-new-cluster`** (destructive) on a single surviving member: it
   rewrites membership to itself. Writes acknowledged by the lost majority but
   not yet replicated to this member are lost. Take a copy of the data dir
   first, prove this member has the highest raft index of the survivors, and
   plan the step that removes the flag after the restart, otherwise every
   restart resets membership again.

## Snapshot

```bash
etcdctl --endpoints=https://127.0.0.1:2379 <tls flags> snapshot save /var/lib/etcd/snap-$(date +%F-%H%M).db
etcdutl snapshot status /path/to/snap.db -w table
talosctl --context <talos-ctx> --nodes <cp-ip> etcd snapshot ./db.snapshot
```

- Save the snapshot to a path that is really mounted on the host when running
  inside a pod, then copy it off the node.
- `etcdctl snapshot status` and `etcdctl snapshot restore` are deprecated since
  3.5 and removed in 3.6. Use `etcdutl`.
- A snapshot is not a backup until it is copied off the cluster and a restore
  was tested.

## Restore (destructive)

1. Stop every kube-apiserver (kubeadm: move the static pod manifests out of
   `/etc/kubernetes/manifests`), then stop etcd on every member.
2. Keep the old data dirs, do not delete them.
3. On **every** member restore from the **same** snapshot into a new data dir:

```bash
etcdutl snapshot restore snap.db \
  --name <member-name> \
  --initial-cluster <m1>=https://<ip1>:2380,<m2>=https://<ip2>:2380,<m3>=https://<ip3>:2380 \
  --initial-cluster-token <new-token> \
  --initial-advertise-peer-urls https://<this-ip>:2380 \
  --data-dir /var/lib/etcd-restored \
  --bump-revision 1000000000 --mark-compacted
```

   `--bump-revision` with `--mark-compacted` makes the revision jump forward so
   that watchers (apiserver, controllers) do not keep a cache newer than the
   restored data. Use `--skip-hash-check` only for a DB file copied from a
   data dir, not for a real snapshot.
4. Point etcd at the new data dir, start all members, verify
   `endpoint status --cluster`, then start the apiservers.
5. Restart controller-manager, scheduler and kubelets so they drop caches;
   then check that the objects you expect exist.

Talos: `talosctl bootstrap --recover-from=./db.snapshot` on one control plane
node after the etcd data on all control plane nodes was wiped (follow the
Talos disaster recovery guide; `--recover-skip-hash-check` only for a copied
DB file).
