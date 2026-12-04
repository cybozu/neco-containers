# Metrics

neco-exporter exports metrics from the following collectors.  
Each collector's name should appear in `--collectors` (comma-separated list) to activate.  
Each collector's scope should match `--scope` to use.

| Collector                 | Scope     | Description                         |
| ------------------------- | --------- | ----------------------------------- |
| [`bpf`](#bpf)                         | `node`    | Measure BPF Program performance     |
| [`cert`](#cert)                       | `cluster` | Monitor TLS certificate expiration  |
| [`ciliumid`](#ciliumid)               | (both)    | Count and describe Cilium identities |
| [`cpupinning`](#cpupinning)           | `node`    | Report CPUs exclusively allocated to containers |
| [`kubelet`](#kubelet)                 | `node`    | Report kubelet's systemReserved cpu/memory |
| [`networkfence`](#networkfence)       | `cluster` | Monitor NetworkFence resources      |
| [`nicirq`](#nicirq)                   | `node`    | Report which CPU handles each NIC queue interrupt |
| [`route`](#route)                     | `node`    | Watch default routes of the node   |
| [`collector`](#collector)             | (both)    | neco-exporter and collectors status |

## bpf

### `bpf_run_time_seconds_total`

Cumulative execution time for the BPF Program.

| Label       | Condition | Description                  |
| ----------- | --------- | ---------------------------- |
| `id`        | (Always)  | BPF Program ID               |
| `type`      | (Always)  | BPF Program Type             |
| `name`      | (Always)  | BPF Program Name             |
| `ifindex`   | TCX       | Attached TCX ifindex         |
| `direction` | TCX       | Attached TCX Direction       |
| `namespace` | TCX & Pod | Namespace of attached device |
| `pod`       | TCX & Pod | Pod of attached device       |
| `container` | TCX & Pod | Container of attached device |

### `bpf_run_count_total`

Execution count for the BPF Program.

See [`bpf_run_time_seconds_total`](#bpf_run_time_seconds_total) for the associated labels.

## cert

### `cert_expiration_time_seconds`

Expiration (`notAfter`) of TLS certificates.
It appears only for Kubernetes Secrets not maintained by cert-manager.

| Label       | Description         |
| ----------- | ------------------- |
| `namespace` | Namespace of Secret |
| `name`      | Name of Secret      |

## ciliumid

The `cluster` scope reports `CiliumIdentity` resources, and the `node` scope reports identities of Pods on the node.

### `ciliumid_identity_count`

Scope: `cluster`

Number of `CiliumIdentity` resources for the namespace.

| Label       | Description           |
| ----------- | --------------------- |
| `namespace` | Namespace of Identity |

### `ciliumid_identity_info`

Scope: `cluster`

Info metric with a constant value of `1` for each `CiliumIdentity` resource.
It exposes the `security-labels` of the identity, i.e. the labels Cilium used to allocate the identity.

| Label                  | Condition  | Description                                                                 |
| ---------------------- | ---------- | --------------------------------------------------------------------------- |
| `identity`             | (Always)   | Numeric identity (name of `CiliumIdentity`)                                 |
| `uid`                  | (Always)   | UID of `CiliumIdentity`                                                     |
| `namespace`            | Namespaced | Value of `k8s:io.kubernetes.pod.namespace` security label                   |
| `security_labels`      | (Always)   | All security labels in the same format as Hubble metrics' `identity` context |
| `label_<source>_<key>` | (Dynamic)  | One label for each security label; the set differs between identities       |

`security_labels` is the sorted list of `<source>:<key>=<value>` (or `<source>:<key>` if the value is empty) joined by `,`.
This is identical to the value of `source` / `destination` labels of Hubble metrics with `sourceContext=identity` / `destinationContext=identity`,
so it can be used to join them, e.g.:

```promql
hubble_flows_processed_total
  * on (source) group_left (identity, namespace)
    label_replace(neco_cluster_ciliumid_identity_info, "source", "$1", "security_labels", "(.*)")
```

Security label keys (`<source>:<key>`) are converted to `label_*` names by prefixing `label_` and
replacing every character other than `[a-zA-Z0-9_]` with `_`.
For example, `k8s:identity.neco.cybozu.io/app` becomes `label_k8s_identity_neco_cybozu_io_app`.
`k8s:io.kubernetes.pod.namespace` is not converted because it is exposed as `namespace`.
If multiple keys are converted to the same name, the value of the label becomes `<CONFLICTED>`.
This cannot be an actual Kubernetes label value. The original values are still available in `security_labels`.

### `ciliumid_identity_pods`

Scope: `node`

Number of Pods on the node having the identity, as reported by the local cilium-agent.
When no Pod on the node has the identity, the series disappears instead of becoming `0`,
so `unless ... offset <duration>` can detect identities newly appearing on the node.

Endpoints that are not Pods (e.g. the host) and Pods with a reserved identity (e.g. `reserved:init`) are not counted.

| Label             | Description                                                                     |
| ----------------- | ------------------------------------------------------------------------------- |
| `node`            | Name of the node                                                                |
| `security_labels` | Security labels of the identity, identical to `security_labels` of `ciliumid_identity_info` |

## cpupinning

### `cpupinning_info`

Info metric with a constant value of `1` for each CPU exclusively allocated to a container by kubelet's static CPU manager policy.
It is read from `List` of kubelet's PodResources API (`/var/lib/kubelet/pod-resources/kubelet.sock`).
Containers in the shared pool have no series.

| Label       | Description                                        |
| ----------- | -------------------------------------------------- |
| `node`      | Node name (from the `NODE_NAME` env var)           |
| `namespace` | Namespace of the Pod                               |
| `pod`       | Name of the Pod                                    |
| `container` | Name of the container                              |
| `cpu`       | Logical CPU number, same as `cpu` of node_exporter |

Join with node_exporter to get the usage of the pinned CPUs, e.g. when its series have the `node` label:

```promql
sum without (mode) (rate(node_cpu_seconds_total{mode!~"idle|iowait"}[5m]))
  * on (node, cpu) group_left (namespace, pod, container)
    neco_node_cpupinning_info
```

## kubelet

### `kubelet_system_reserved`

CPU and memory reserved via kubelet's `systemReserved` config (as opposed to
`kubeReserved`, which this collector does not report), read once at startup.
Labeled the same way as `kube_node_status_allocatable`.

| Label      | Description                                  |
| ---------- | --------------------------------------------- |
| `node`     | Node name (from the `NODE_NAME` env var)      |
| `resource` | Reserved resource (`cpu` or `memory`)         |
| `unit`     | Unit of `resource` (`core` or `byte`)         |

## nicirq

### `nicirq_queue_cpu`

The CPU that a NIC queue interrupt is actually delivered to, read from
`/proc/irq/<N>/effective_affinity_list` on every collection. One series per
queue interrupt whose action name looks like `<driver>-<device>-TxRx-<queue>`
(the naming used by the `ice` driver).

This exists to detect the placement that degraded MySQL in 2026-04: after the
`ice` driver stopped applying IRQ affinity itself, the kernel default can put
every queue interrupt of a NIC on the CPUs of one NUMA node. The spread is
derived in PromQL, per device, as the number of distinct CPUs divided by the
number of queues; 1.0 means one CPU per queue, 0.125 means 64 queues on 8 CPUs.

```
count by (node, device) (count_values by (node, device) ("cpu", neco_node_nicirq_queue_cpu))
  / count by (node, device) (neco_node_nicirq_queue_cpu)
```

`smp_affinity` and `affinity_hint` are deliberately not exported: on
single-NUMA nodes the hint never matches the effective CPU, so they cannot
serve as a health signal.

| Label    | Description                                                        |
| -------- | ------------------------------------------------------------------ |
| `node`   | Node name (from the `NODE_NAME` env var)                           |
| `driver` | Driver prefix of the action name (`ice`)                           |
| `device` | Device part of the action name (`eno12399np0`, or `0000:c4:00.0:ctrl` for the control queue) |
| `queue`  | Queue index (`TxRx-<queue>`)                                       |

### `nicirq_skipped_queues`

Number of queue interrupts left out of `nicirq_queue_cpu` in the latest
collection, per reason. A queue that cannot be attributed to exactly one CPU is
skipped rather than failing the whole collection, so that one odd or vanishing
IRQ does not hide the metrics of the healthy ones. Every reason is reported on
every collection (0 when nothing was skipped); a persistent non-zero value means
the procfs layout or the driver's handler naming differs from what the collector
expects. A log line is written only when the counts change, not on every
collection; the metric is the signal to alert on. A node whose NIC stopped producing `nicirq_queue_cpu` altogether can be
found by joining on the scrape target (`collector_health` carries no `node`
label, but both series come from the same pod):

```
neco_node_collector_health{collector="nicirq"} == 1
  unless on (instance) count by (instance) (neco_node_nicirq_queue_cpu)
```

| Label    | Description                                                                 |
| -------- | --------------------------------------------------------------------------- |
| `node`   | Node name (from the `NODE_NAME` env var)                                    |
| `reason` | `read_error` (directory or `effective_affinity_list` unreadable), `not_single_cpu` (`effective_affinity_list` is not a single CPU number; on x86 a vector is bound to one CPU, so this covers an empty list, a range, or garbage), `unmatched_action` (contains `TxRx` but does not fit `<driver>-<device>-TxRx-<queue>`) |

## networkfence

### `networkfence_info`

Information about `NetworkFence` resources.

| Label         | Description                                  |
| ------------- | -------------------------------------------- |
| `name`        | Name of NetworkFence                         |
| `driver`      | CSI driver name                              |
| `fence_state` | Fence state (`Fenced`/`Unfenced`)            |
| `result`      | Operation result (e.g. `Succeeded`/`Failed`) |

## route

The `route` collector watches the IPv4 default routes (`0.0.0.0/0`) in the main table of the node.
The Pod must use `hostNetwork: true`.

It keeps a copy of the table, taken by dumps.
It dumps the table when route notifications arrive, at most once a second,
and every 30 seconds, because Linux does not notify some removals, e.g. routes removed when their device goes down.
The exporter fails at the start if the table cannot be read within 60 seconds.
After that, if no dump succeeds for 60 seconds, e.g. every dump is interrupted by changes, the collector reports no metrics and `collector_health` becomes `0`.

Run it alone in a dedicated DaemonSet (`--collectors=route`).
A node losing its default route may also lose the route to the scraper.
The logs and `route_changes_total` still record the outage if the process keeps running,
so do not enable collectors that may stop or restart the Pod together, e.g. the ones using the Kubernetes API.
The counters are reset when the exporter restarts.

| Level  | Message                     | Attributes                                     |
| ------ | --------------------------- | ---------------------------------------------- |
| `INFO` | `default route changed`     | `op`, `metric`, `protocol`, `type`, `nexthops` |
| `WARN` | `default route is missing`  | `detected_by`, `not_before`                    |
| `INFO` | `default route is restored` | `detected_by`, `not_before`                    |

`default route changed` is logged for every notification of a default route.
Changes without notifications, e.g. next hops marked dead, are not logged.

`default route is missing` and `default route is restored` are logged when `route_default_present` changes.
The change happened after `not_before`, or a few milliseconds before it for `detected_by="notification"`:

- `detected_by="notification"`: `not_before` is when the first notification of a default route since the previous dump was handled.
  If a default route was removed without a notification, e.g. by a link down, the change may have happened before it, after the previous dump.
- `detected_by="dump"`: `not_before` is the start of the previous dump, normally within 30 seconds.

At the start, `default route is missing` is logged without `not_before` if the node has no default route.

### `route_default_present`

`1` if the main table has a default route, even one without usable next hops, `0` otherwise.
To alert when the node cannot use its default routes:

```promql
sum by (node) (neco_node_route_default_nexthops) == 0 or neco_node_route_default_present == 0
```

| Label  | Description                              |
| ------ | ---------------------------------------- |
| `node` | Node name (from the `NODE_NAME` env var) |

### `route_default_nexthops`

Number of usable next hops of the default routes with the metric.
Next hops marked `dead` or `linkdown` are not counted, and routes other than `unicast`, e.g. `unreachable`, have none.
Routes using nexthop objects (`nhid`) are counted as one next hop.

| Label    | Description                                                 |
| -------- | ----------------------------------------------------------- |
| `node`   | Node name (from the `NODE_NAME` env var)                    |
| `metric` | Metric (priority) of the route, e.g. `32` for BIRD's routes |

### `route_changes_total`

Number of IPv4 route notifications for the main table.
A steady rate of `op="delete"` with `protocol="bird"` means that BIRD deletes and adds the same routes repeatedly.

| Label      | Description                                                    |
| ---------- | -------------------------------------------------------------- |
| `node`     | Node name (from the `NODE_NAME` env var)                       |
| `protocol` | Routing protocol of the route                                  |
| `op`       | `add`, `replace` (an existing route was replaced), or `delete` |
| `default`  | `true` for default routes, `false` for the other routes        |

## collector

### `collector_leader`

Report if the pod is elected as a leader by controller-runtime.

### `collector_health`

Report if the collector successfully collect its metrics or not.

| Label       | Description    |
| ----------- | -------------- |
| `collector` | Collector Name |

### `collector_process_seconds`

Elapsed time to collect metrics from the collector.

| Label       | Description    |
| ----------- | -------------- |
| `collector` | Collector Name |
