# Stretched and multi-zone clusters: Ready is not "works"

Probes answer "is the process alive locally", not "can it serve a request
through a partially broken network". The goal of every fix here is to make
Ready mean "works" again and to stop sending traffic where it cannot be
served.

## Facts to collect first

- Sites or zones, which nodes are where, where the witness is.
- RTT and bandwidth between every pair of sites, measured, not assumed.
- etcd and control plane layout per zone; Kubernetes, CNI and etcd versions.
- The requirement in one sentence, for example: "loss of any site or of the
  link between any two sites must not take the platform down".

## Failure matrix, not one scenario

Test each case separately; the partial ones teach the most.

1. Full loss of one site.
2. Partial partition: A and B lose each other, the witness still sees both.
3. One-way (asymmetric) cut: A reaches B, B's replies do not reach A.
4. Stateful filtering: new connections are dropped, established ones live on.
5. Flapping link.

## Symptom as a signal mismatch

"All pods Ready, all probes green, the service does not work" and "the API
servers report that they are fine". For each green signal write down which
question it answers and which it does not. Confirm with an end-to-end request
along the real client path from every site.

## Checklist

1. **etcd leader.** Where is the leader of each etcd cluster, and does it see
   every member? (`etcdctl endpoint status --cluster`, `talosctl etcd status`.)
   In a partial partition the leader may keep a quorum through the witness
   while a follower cannot reach it. Moving leadership to the member that sees
   everyone is the least destructive fix.
2. **Who serves `kubernetes.default` (10.96.0.1).** Which apiservers are in
   the `default/kubernetes` EndpointSlice? Does an apiserver whose etcd has no
   quorum still publish itself and accept TCP? Check
   `kubectl get --raw='/readyz?verbose'` against each apiserver directly.
3. **How kubelets reach the API.** Through a local load balancer (on Talos
   KubePrism, by default on `localhost:7445`) or a VIP. Does that balancer pick
   backends by TCP connect or by `/readyz`? An apiserver without quorum often
   accepts TCP fastest of all.
4. **Topology-aware routing.** `spec.trafficDistribution` on Services,
   topology hints, and whether your datapath (kube-proxy, Cilium, other)
   implements the value you set on your Kubernetes version. Do not-ready
   endpoints carry a zone?
5. **Ingress and Gateway.** Does the proxy (Envoy or other) know about zones,
   or does it balance across all of them? What happens to keep-alive
   connections already open to a dead zone?
6. **Fan-out services** (logs, metrics, search with shards in every zone): what
   happens to a query when one shard is unreachable and its timeout is long?
7. **apiserver → etcd.** Does each apiserver talk to a local etcd member, a
   zonal Service, or all members? A headless list of all members spreads the
   partition to every apiserver.
8. **Asymmetric cuts, stateful cuts and flaps.** Is there hysteresis, or does
   leadership and routing bounce with every flap?

## Method notes

- Find the "honest but wrong" choice: the balancer honestly picked the fastest
  backend, which did not work. Components rarely lie; they answer a different
  question.
- Separate bugs from design properties before fixing. Losing writes on
  `--force-new-cluster` is how Raft membership works, not a bug.
- Fix through public APIs and flags, without forks or replaced images. Name
  the cost of every fix (extra latency, extra storage, lost outlier detection).
- Check hidden consumers of your change: who else reads that EndpointSlice,
  label or Service. Staging may work only because of an in-memory cache that
  survives until the next reboot.
- Numbers before and after (failover time, lost writes per run) with raw logs.
  Mark hypotheses as hypotheses.
