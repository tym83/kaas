# Controller misbehaviour checklist

A controller is a loop: watch through an informer cache → compare desired with
actual → act through the API → report status. Every symptom maps to one of
those steps.

## "I applied it and nothing happens"

- Compare `metadata.generation` with `status.observedGeneration` (and the
  `observedGeneration` inside each condition). If it does not grow, the
  controller has not processed the new spec: it is down, not leader, stuck on
  another object, or filters the object out.
- Is the controller running and is it the leader? Check its Lease in its
  namespace (`kubectl --context <ctx> get lease -n <ns>`), then its logs.
- Does the controller's cache see the object at all? Label or field selectors
  on the cache, a namespace-restricted manager, or a missing RBAC `list`/`watch`
  verb hide objects without any error on the object itself.
- Events on the object (`kubectl events --for <kind>/<name>`).

## "Who changed this field" and fights

- `kubectl get <kind> <name> -o yaml --show-managed-fields`: which manager owns
  each field and through which operation (Apply or Update).
- Ping-pong: two managers apply the same field with force, or a controller
  uses Update while a GitOps tool uses server-side apply. The value flips on
  every reconcile; `resourceVersion` grows constantly.
- A changed `FieldOwner` between controller versions leaves the old manager
  owning fields; the new one cannot remove them by omission.
- Mixing client-side apply and server-side apply on the same object
  (`kubectl.kubernetes.io/last-applied-configuration` plus SSA managers) gives
  surprising field removals.
- Conflicts (`409 Conflict`, "the object has been modified") in logs are
  normal under load if the controller retries; a constant stream means it
  writes from a stale copy.

## Cache traps

- Read-after-write: the cache is eventually consistent. A controller that
  creates an object and immediately reads it from the cache may not find it
  and create a duplicate. Deterministic names or reading through the API
  client avoids it.
- Mutating objects returned from the cache (including inside predicates)
  corrupts the shared cache for every other reader. Deep-copy first.
- `MatchingLabels` on a cache without an index is a linear scan over all
  objects.
- Memory bloat: caching all Secrets, all ConfigMaps, `managedFields` and
  `Node.status.images` across a big cluster. Strip fields with a transform or
  narrow the cache.

## Deletion stuck

- Namespace stuck `Terminating`: `kubectl get namespace <ns> -o yaml` shows in
  `status.conditions` which resources remain and which finalizers block. It is
  almost always a custom resource whose controller is gone or broken.
- An object stuck with `deletionTimestamp`: see `metadata.finalizers` and find
  the controller that owns each finalizer. Bring that controller back first.
  Removing a finalizer by hand is destructive: the external resource it
  protects (volume, load balancer, DNS record) is leaked or left half-deleted.
  Dump the object with `-o yaml`, record what is skipped, get human approval.

## Webhooks

- `kubectl get validatingwebhookconfigurations,mutatingwebhookconfigurations
  -o yaml`, then for each webhook: `failurePolicy`, `timeoutSeconds`, `rules` (operations, resources),
  `namespaceSelector`. A dead webhook with `failurePolicy: Fail` blocks every
  matching request; on `DELETE` it blocks deletion of a whole class of
  resources.
- Conversion webhooks: a CRD with several versions converts on every read in a
  non-storage version. A conversion webhook near its timeout makes every LIST
  slow or failing. Check `spec.conversion` and `status.storedVersions` of the
  CRD.
- APIService for aggregated APIs: `kubectl get apiservices` and its
  `Available` condition. A broken aggregated API makes discovery fail and
  breaks namespace deletion and `kubectl api-resources`.

## Scale

Count API calls at a thousand objects: one GET per object per reconcile does
not scale; statuses should come in one LIST. Pull through watches is more
reliable than push, even if slower.
