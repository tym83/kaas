# DRBD and LINSTOR: diagnosis and recovery

LINSTOR is "Kubernetes for block devices": the controller holds the desired
state, satellites on the nodes make DRBD and LVM/ZFS match it. Two sources of
truth can disagree: what LINSTOR thinks and what the kernel has. Always check
both.

## Facts to collect first

- DRBD kernel module version (`cat /proc/drbd` on DRBD 9 prints only the
  version), `drbd-utils` version, LINSTOR controller and satellite versions,
  storage pool type (LVM, LVM thin, ZFS).
- Replica count and where the diskless (TieBreaker) replicas live.
- Which node is Primary right now (the VM or pod that uses the volume).

## Diagnosis order

1. **LINSTOR view** (via the controller, e.g. `kubectl exec deploy/linstor-controller -- linstor ...`):

   ```bash
   linstor n l                  # node list: is every satellite ONLINE?
   linstor r l -r <res>         # resource list: state per replica
   linstor r l --faulty         # only replicas that are not healthy
   linstor v l -r <res>         # volume list: State, Allocated, device path
   linstor err l                # error reports of controller and satellites
   ```

   A replica in `Unknown` almost always means its satellite is OFFLINE: check
   the satellite pod or service first.
2. **Node view:** `drbdadm status <res>` on each node that has a replica: role,
   disk state, connection state per peer, replication progress.
3. **Low level:** `drbdsetup status <res> --verbose --statistics`: node IDs,
   `out-of-sync` counters, `pending`/`unacked`. `drbdsetup` talks to the kernel
   directly and needs no config file, so it also shows resources LINSTOR has
   already forgotten.
4. **Kernel log:** `dmesg | grep <res>` (or `talosctl dmesg` on Talos).

## Signatures

| What you see | What it means |
|---|---|
| `Split-Brain detected but unresolved, dropping connection!` | Both sides were Primary or wrote while disconnected. Connection goes StandAlone. |
| `uuid_compare()=unrelated-data` and `Unrelated data, aborting!` | Data generations have no common history. Reconnect cannot fix it; the replica has to be recreated. |
| `Peer presented a node_id of X instead of Y` | Node IDs in the configuration disagree between peers (a known bug in old LINSTOR versions). Compare `drbdsetup status --verbose` on both sides. |
| `Declined by peer` on disconnect | The peer refuses the state change, usually because it would lose its only UpToDate source. |
| Sync stuck at 0% | Stale connection state. Reconnect that peer, then `down`/`up`. |
| Two UpToDate replicas with very different Allocated in `linstor v l` | On thick pools this is a strong hint of a corrupted bitmap; on thin pools Allocated may differ legitimately. Prove it with `drbdadm verify`. |

Disk states: `UpToDate` is a good copy; `Outdated` knows it is behind;
`Inconsistent` is mid-sync and unusable as a source; `Consistent` has
self-consistent data but does not know whether it is current; `Diskless` is a
network-only replica. Connection `StandAlone` means DRBD gave up and will not
retry by itself.

## Recovery ladder

Before any rung marked destructive: move the workload to the healthy replica,
take an external snapshot or stop the workload, and prove which copy is good
(UpToDate on the surviving side, data generation UUIDs from
`drbdadm show-gi <res>`, application-level check). Show the plan with the
chosen victim to a human.

1. **Targeted reconnect** of one peer:
   `drbdadm disconnect <res>:<peer>` then `drbdadm connect <res>:<peer>`.
2. **Reconnect the whole resource:** `drbdadm disconnect <res>`,
   `drbdadm connect <res>`.
3. **`drbdadm down <res>` / `drbdadm up <res>`** on the stuck node (the device
   must not be in use there).
4. **Split-brain, destructive:** on the side whose changes you throw away,
   `drbdadm disconnect <res>` then `drbdadm connect --discard-my-data <res>`;
   on the surviving side, if it is StandAlone, `drbdadm connect <res>:<victim>`.
   `--discard-my-data` has an effect only in a split-brain situation.
5. **Full resync from the peer, destructive:** `drbdadm disconnect <res>`,
   `drbdadm invalidate <res>`, `drbdadm connect <res>` on the replica you
   sacrifice.
6. **Recreate the replica, destructive:** `linstor r d <node> <res>` then
   `linstor rd ap <res>` (auto-place brings the replica count back), watch
   `linstor r l -r <res>` until it is UpToDate. Replicas exist to be recreated.
7. **Forgotten resource:** LINSTOR no longer knows it (`linstor r l -r <res>`
   is empty) but the kernel still has it: `drbdsetup down <res>` on that node.
8. **Dead node, destructive:** `linstor node lost <node>` removes the node and
   all its resources from LINSTOR. If the node comes back with old DRBD
   devices they will conflict; wipe or reinstall it before it rejoins.

If a rung did not help, climb one rung. Do not repeat the same command.

## Corrupted bitmap

`drbdadm verify <res>:<peer>` compares blocks online and marks differences as
out-of-sync; it needs `verify-alg` configured (in LINSTOR via the DRBD options
of the resource definition or group, for example `--verify-alg crc32c`).
After verify, disconnect and connect to resync the marked blocks. If the
changelog itself is bad, new replicas inherit it: the full fix is to stop the
workload or take an external snapshot, rewrite the device onto itself so every
block is replicated, then recreate the bad replica. That rewrite is
destructive and must be confirmed by a human.

## Rules

- Never use `allow-two-primaries` except for the short window of a live
  migration.
- Do not stack replication: no DRBD under etcd or a replicated database.
- A snapshot is not a backup.
