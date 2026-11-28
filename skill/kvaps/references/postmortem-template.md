# Postmortem template

Blameless and factual. The question is "how do we fix this, and how do we fix
the process", never "who did it". Raw material: the incident channel, the
UPDs, the agent session and the commands with their real output.

```markdown
# <Factual title. A paradox is fine ("Everything is Ready and nothing works"), drama is not.>

## What happened and the requirement
One or two sentences. State the scope: "we only cover the case when ...".
The requirement the system failed: "<one sentence>".

## Facts
Topology, versions (Kubernetes, CNI, etcd, DRBD, OS), numbers (RTT, load,
sizes), cluster contexts. Timeline in UTC.

## Root cause, up front
One sentence. If it is not known, write "root cause not yet known" and say
what is known.

## Why the green signals lied
Which signals were green (Ready, probes, metrics, dashboards) and which
question each of them really answered.

## Analysis by layer
For each layer, top-down or along the request path:

### <Layer: finding as a heading>
- What broke: real command output, with the prompt showing where it ran
  (`root@node-1:~#`, `kubectl --context prod ...`).
- Why: the mechanism, with a link to the code or upstream issue and the
  version.
- What we did: the command, the output after it, one-line verdict.
- Cost of the fix.
- Dead ends: what we tried that did not help, and why.

## Side effects
Other consumers affected by the fix (who else reads that object, label,
EndpointSlice).

## Numbers before and after
Failover time, error rate, lost writes, latency. Link raw logs.

## Open questions and hypotheses
Each one explicitly marked as a hypothesis, with how to check it.

## Workarounds and target fixes
| Workaround (temporary) | Target fix | Upstream issue / PR | Owner |
|---|---|---|---|

## What we change
Monitoring, alerts, tests, runbooks, process. Every item has one owner and a
date.

## Communication
What was told to affected users and when.

## Credits
Who found, suggested and fixed what.

## UPD
Appended as new facts appear. Earlier text is never rewritten.
```

Tone: calm, short rule-like sentences ("If the leader does not see a member
and another member sees everyone, the leader hands leadership to that
member"). Mistakes are admitted plainly. A risk is stated once and clearly.
