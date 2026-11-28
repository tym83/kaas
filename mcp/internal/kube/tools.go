package kube

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Config holds the server-wide targets. Context may be empty, then every call
// must pass its own context.
type Config struct {
	Context      string
	Kubeconfig   string
	TalosContext string
	Talosconfig  string
	MaxBytes     int
	Kubectl      string
	Talosctl     string
}

// Service builds argv for every tool, guards it and runs it.
type Service struct {
	Cfg    Config
	Runner Runner
}

// NewService fills defaults.
func NewService(cfg Config, r Runner) *Service {
	if cfg.Kubectl == "" {
		cfg.Kubectl = "kubectl"
	}
	if cfg.Talosctl == "" {
		cfg.Talosctl = "talosctl"
	}
	if cfg.MaxBytes == 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	return &Service{Cfg: cfg, Runner: r}
}

// Target holds the context and namespace fields shared by Kubernetes tools.
type Target struct {
	Context       string `json:"context,omitempty" jsonschema:"kubeconfig context; only needed when the server was started without --context, must match it otherwise"`
	Namespace     string `json:"namespace,omitempty" jsonschema:"namespace"`
	AllNamespaces bool   `json:"all_namespaces,omitempty" jsonschema:"query all namespaces"`
}

// GetInput is the input of k8s_get.
type GetInput struct {
	Target
	Resource      string `json:"resource" jsonschema:"resource type, comma-separated types or type/name, e.g. pods, deploy/web, pods,svc; Secrets are refused"`
	Name          string `json:"name,omitempty" jsonschema:"object name"`
	Selector      string `json:"selector,omitempty" jsonschema:"label selector, e.g. app=web"`
	FieldSelector string `json:"field_selector,omitempty" jsonschema:"field selector, e.g. status.phase!=Running"`
	Output        string `json:"output,omitempty" jsonschema:"output format: wide (default), yaml, json or name"`
}

// DescribeInput is the input of k8s_describe.
type DescribeInput struct {
	Target
	Resource string `json:"resource" jsonschema:"resource type or type/name; Secrets are refused"`
	Name     string `json:"name,omitempty" jsonschema:"object name"`
	Selector string `json:"selector,omitempty" jsonschema:"label selector"`
}

// LogsInput is the input of k8s_logs.
type LogsInput struct {
	Context    string `json:"context,omitempty" jsonschema:"kubeconfig context; only needed when the server was started without --context"`
	Namespace  string `json:"namespace,omitempty" jsonschema:"namespace"`
	Pod        string `json:"pod" jsonschema:"pod name or type/name, e.g. deploy/web"`
	Container  string `json:"container,omitempty" jsonschema:"container name"`
	Tail       int    `json:"tail,omitempty" jsonschema:"number of last lines, default 200, max 5000"`
	Since      string `json:"since,omitempty" jsonschema:"only logs newer than this duration, e.g. 10m or 2h"`
	Previous   bool   `json:"previous,omitempty" jsonschema:"logs of the previous (crashed) container instance"`
	Timestamps bool   `json:"timestamps,omitempty" jsonschema:"prefix lines with timestamps"`
}

// EventsInput is the input of k8s_events.
type EventsInput struct {
	Target
	For   string `json:"for,omitempty" jsonschema:"only events for this object, kind/name, e.g. pod/web-0"`
	Types string `json:"types,omitempty" jsonschema:"Normal, Warning or Normal,Warning"`
}

// TopInput is the input of k8s_top.
type TopInput struct {
	Target
	Kind       string `json:"kind" jsonschema:"pod or node"`
	Name       string `json:"name,omitempty" jsonschema:"pod or node name"`
	Selector   string `json:"selector,omitempty" jsonschema:"label selector"`
	Containers bool   `json:"containers,omitempty" jsonschema:"per-container usage (pods only)"`
	SortBy     string `json:"sort_by,omitempty" jsonschema:"cpu or memory"`
}

// APIResourcesInput is the input of k8s_api_resources.
type APIResourcesInput struct {
	Context    string `json:"context,omitempty" jsonschema:"kubeconfig context; only needed when the server was started without --context"`
	APIGroup   string `json:"api_group,omitempty" jsonschema:"only this API group, e.g. apps or storage.k8s.io"`
	Namespaced *bool  `json:"namespaced,omitempty" jsonschema:"only namespaced (true) or cluster-scoped (false) resources"`
}

// NodeDiagInput is the input of node_diag.
type NodeDiagInput struct {
	TalosContext string   `json:"talos_context,omitempty" jsonschema:"talosconfig context; only needed when the server was started without --talos-context"`
	Nodes        []string `json:"nodes" jsonschema:"Talos node IPs or hostnames"`
	Command      string   `json:"command" jsonschema:"one of: members, service, dmesg, etcd_members, etcd_status"`
	Service      string   `json:"service,omitempty" jsonschema:"for command=service: one service id, e.g. etcd or kubelet; empty lists all"`
	Lines        int      `json:"lines,omitempty" jsonschema:"for command=dmesg: number of last lines, default 300, max 5000"`
}

// EtcdInput is the input of etcd_status.
type EtcdInput struct {
	Context   string `json:"context,omitempty" jsonschema:"kubeconfig context; only needed when the server was started without --context"`
	Namespace string `json:"namespace,omitempty" jsonschema:"namespace of the etcd pods, default kube-system"`
	Pod       string `json:"pod,omitempty" jsonschema:"etcd pod; default: the first pod with label component=etcd"`
	Container string `json:"container,omitempty" jsonschema:"container in the pod, default etcd"`
	Command   string `json:"command" jsonschema:"one of: endpoint_status, endpoint_health, member_list"`
	Endpoints string `json:"endpoints,omitempty" jsonschema:"etcd client URL inside the pod, default https://127.0.0.1:2379"`
	CACert    string `json:"cacert,omitempty" jsonschema:"CA path inside the pod, default /etc/kubernetes/pki/etcd/ca.crt (kubeadm)"`
	Cert      string `json:"cert,omitempty" jsonschema:"client cert path inside the pod, default /etc/kubernetes/pki/etcd/server.crt"`
	Key       string `json:"key,omitempty" jsonschema:"client key path inside the pod, default /etc/kubernetes/pki/etcd/server.key"`
}

// LinstorInput is the input of linstor_status.
type LinstorInput struct {
	Context   string `json:"context,omitempty" jsonschema:"kubeconfig context; only needed when the server was started without --context"`
	Namespace string `json:"namespace,omitempty" jsonschema:"namespace of the LINSTOR controller, auto: piraeus-datastore, then cozy-linstor"`
	Target    string `json:"target,omitempty" jsonschema:"controller pod or type/name, default deploy/linstor-controller"`
	Container string `json:"container,omitempty" jsonschema:"container in the pod"`
	Command   string `json:"command" jsonschema:"one of: resource_list (r l), volume_list (v l), node_list (n l)"`
	Resource  string `json:"resource,omitempty" jsonschema:"only this resource (resource_list and volume_list)"`
}

// Kubernetes defaults for etcd and LINSTOR.
const (
	defaultEtcdNamespace    = "kube-system"
	defaultEtcdContainer    = "etcd"
	defaultEtcdEndpoint     = "https://127.0.0.1:2379"
	defaultEtcdCACert       = "/etc/kubernetes/pki/etcd/ca.crt"
	defaultEtcdCert         = "/etc/kubernetes/pki/etcd/server.crt"
	defaultEtcdKey          = "/etc/kubernetes/pki/etcd/server.key"
	defaultLinstorNamespace = "piraeus-datastore"
	defaultLinstorTarget    = "deploy/linstor-controller"
	defaultLogTail          = 200
	defaultDmesgLines       = 300
	maxLines                = 5000
)

// resolveContext picks the effective kube context. A context pinned at
// startup cannot be switched per call.
func resolveContext(pinned, perCall string) (string, error) {
	switch {
	case pinned == "" && perCall == "":
		return "", ErrNoContext
	case pinned == "":
		return perCall, validateContext(perCall)
	case perCall != "" && perCall != pinned:
		return "", fmt.Errorf("refused: server is pinned to context %q, call asked for %q", pinned, perCall)
	}
	return pinned, nil
}

func (s *Service) kubectlBase(perCall string) ([]string, error) {
	ctx, err := resolveContext(s.Cfg.Context, perCall)
	if err != nil {
		return nil, err
	}
	argv := []string{"--context=" + ctx}
	if s.Cfg.Kubeconfig != "" {
		argv = append(argv, "--kubeconfig="+s.Cfg.Kubeconfig)
	}
	return argv, nil
}

func appendNamespace(argv []string, t Target) ([]string, error) {
	if t.AllNamespaces {
		if t.Namespace != "" {
			return nil, fmt.Errorf("namespace and all_namespaces are mutually exclusive")
		}
		return append(argv, "--all-namespaces"), nil
	}
	if t.Namespace != "" {
		if err := validateName("namespace", t.Namespace); err != nil {
			return nil, err
		}
		argv = append(argv, "--namespace="+t.Namespace)
	}
	return argv, nil
}

func lines(v, def int) (int, error) {
	switch {
	case v == 0:
		return def, nil
	case v < 0 || v > maxLines:
		return 0, fmt.Errorf("lines must be between 1 and %d", maxLines)
	}
	return v, nil
}

// GetArgs builds kubectl get argv.
func (s *Service) GetArgs(in GetInput) ([]string, error) {
	argv, err := s.kubectlBase(in.Context)
	if err != nil {
		return nil, err
	}
	if err := CheckResourceArg(in.Resource); err != nil {
		return nil, err
	}
	argv = append(argv, "get", in.Resource)
	if in.Name != "" {
		argv = append(argv, in.Name)
	}
	if argv, err = appendNamespace(argv, in.Target); err != nil {
		return nil, err
	}
	if in.Selector != "" {
		argv = append(argv, "--selector="+in.Selector)
	}
	if in.FieldSelector != "" {
		argv = append(argv, "--field-selector="+in.FieldSelector)
	}
	out := in.Output
	if out == "" {
		out = "wide"
	}
	return append(argv, "--output="+out), nil
}

// DescribeArgs builds kubectl describe argv.
func (s *Service) DescribeArgs(in DescribeInput) ([]string, error) {
	argv, err := s.kubectlBase(in.Context)
	if err != nil {
		return nil, err
	}
	if err := CheckResourceArg(in.Resource); err != nil {
		return nil, err
	}
	argv = append(argv, "describe", in.Resource)
	if in.Name != "" {
		argv = append(argv, in.Name)
	}
	if argv, err = appendNamespace(argv, in.Target); err != nil {
		return nil, err
	}
	if in.Selector != "" {
		argv = append(argv, "--selector="+in.Selector)
	}
	return argv, nil
}

// LogsArgs builds kubectl logs argv. Following is never allowed.
func (s *Service) LogsArgs(in LogsInput) ([]string, error) {
	argv, err := s.kubectlBase(in.Context)
	if err != nil {
		return nil, err
	}
	if in.Pod == "" {
		return nil, fmt.Errorf("pod is required")
	}
	argv = append(argv, "logs", in.Pod)
	if argv, err = appendNamespace(argv, Target{Namespace: in.Namespace}); err != nil {
		return nil, err
	}
	if in.Container != "" {
		argv = append(argv, "--container="+in.Container)
	}
	tail, err := lines(in.Tail, defaultLogTail)
	if err != nil {
		return nil, err
	}
	argv = append(argv, "--tail="+strconv.Itoa(tail))
	if in.Since != "" {
		argv = append(argv, "--since="+in.Since)
	}
	if in.Previous {
		argv = append(argv, "--previous")
	}
	if in.Timestamps {
		argv = append(argv, "--timestamps")
	}
	return argv, nil
}

// EventsArgs builds kubectl events argv.
func (s *Service) EventsArgs(in EventsInput) ([]string, error) {
	argv, err := s.kubectlBase(in.Context)
	if err != nil {
		return nil, err
	}
	argv = append(argv, "events")
	if argv, err = appendNamespace(argv, in.Target); err != nil {
		return nil, err
	}
	if in.For != "" {
		argv = append(argv, "--for="+in.For)
	}
	if in.Types != "" {
		argv = append(argv, "--types="+in.Types)
	}
	return argv, nil
}

// TopArgs builds kubectl top argv.
func (s *Service) TopArgs(in TopInput) ([]string, error) {
	argv, err := s.kubectlBase(in.Context)
	if err != nil {
		return nil, err
	}
	switch in.Kind {
	case "pod", "node":
	default:
		return nil, fmt.Errorf("kind must be pod or node")
	}
	argv = append(argv, "top", in.Kind)
	if in.Name != "" {
		argv = append(argv, in.Name)
	}
	if in.Kind == "pod" {
		if argv, err = appendNamespace(argv, in.Target); err != nil {
			return nil, err
		}
		if in.Containers {
			argv = append(argv, "--containers")
		}
	}
	if in.Selector != "" {
		argv = append(argv, "--selector="+in.Selector)
	}
	if in.SortBy != "" {
		argv = append(argv, "--sort-by="+in.SortBy)
	}
	return argv, nil
}

// APIResourcesArgs builds kubectl api-resources argv.
func (s *Service) APIResourcesArgs(in APIResourcesInput) ([]string, error) {
	argv, err := s.kubectlBase(in.Context)
	if err != nil {
		return nil, err
	}
	argv = append(argv, "api-resources")
	if in.APIGroup != "" {
		argv = append(argv, "--api-group="+in.APIGroup)
	}
	if in.Namespaced != nil {
		argv = append(argv, "--namespaced="+strconv.FormatBool(*in.Namespaced))
	}
	return append(argv, "--output=wide"), nil
}

// NodeDiagArgs builds talosctl argv.
func (s *Service) NodeDiagArgs(in NodeDiagInput) ([]string, error) {
	tctx := s.Cfg.TalosContext
	switch {
	case tctx == "" && in.TalosContext == "":
		return nil, fmt.Errorf("%w (talosctl: start with --talos-context or pass talos_context)", ErrNoContext)
	case tctx == "":
		tctx = in.TalosContext
	case in.TalosContext != "" && in.TalosContext != tctx:
		return nil, fmt.Errorf("refused: server is pinned to talos context %q, call asked for %q", tctx, in.TalosContext)
	}
	if len(in.Nodes) == 0 {
		return nil, fmt.Errorf("nodes is required")
	}
	argv := []string{"--context=" + tctx}
	if s.Cfg.Talosconfig != "" {
		argv = append(argv, "--talosconfig="+s.Cfg.Talosconfig)
	}
	argv = append(argv, "--nodes="+strings.Join(in.Nodes, ","))
	switch in.Command {
	case "members":
		argv = append(argv, "get", "members")
	case "service":
		argv = append(argv, "service")
		if in.Service != "" {
			argv = append(argv, in.Service)
		}
	case "dmesg":
		// No --follow: the kernel ring buffer is returned once and trimmed to
		// the last lines. (talosctl's --tail only applies with --follow.)
		argv = append(argv, "dmesg")
	case "etcd_members":
		argv = append(argv, "etcd", "members")
	case "etcd_status":
		argv = append(argv, "etcd", "status")
	default:
		return nil, fmt.Errorf("command must be one of members, service, dmesg, etcd_members, etcd_status")
	}
	return argv, nil
}

// EtcdArgs builds kubectl exec argv running a fixed etcdctl read command.
// pod must already be resolved.
func (s *Service) EtcdArgs(in EtcdInput, pod string) ([]string, error) {
	argv, err := s.kubectlBase(in.Context)
	if err != nil {
		return nil, err
	}
	var sub []string
	switch in.Command {
	case "endpoint_status":
		sub = []string{"endpoint", "status", "--cluster"}
	case "endpoint_health":
		sub = []string{"endpoint", "health", "--cluster"}
	case "member_list":
		sub = []string{"member", "list"}
	default:
		return nil, fmt.Errorf("command must be one of endpoint_status, endpoint_health, member_list")
	}
	ns := or(in.Namespace, defaultEtcdNamespace)
	argv = append(argv, "exec", pod, "--namespace="+ns, "--container="+or(in.Container, defaultEtcdContainer), "--",
		"etcdctl",
		"--endpoints="+or(in.Endpoints, defaultEtcdEndpoint),
		"--cacert="+or(in.CACert, defaultEtcdCACert),
		"--cert="+or(in.Cert, defaultEtcdCert),
		"--key="+or(in.Key, defaultEtcdKey),
		"--write-out=table",
	)
	return append(argv, sub...), nil
}

// EtcdDiscoverArgs builds the argv that finds an etcd pod.
func (s *Service) EtcdDiscoverArgs(in EtcdInput) ([]string, error) {
	argv, err := s.kubectlBase(in.Context)
	if err != nil {
		return nil, err
	}
	return append(argv, "get", "pods", "--namespace="+or(in.Namespace, defaultEtcdNamespace),
		"--selector=component=etcd", "--field-selector=status.phase=Running", "--output=name"), nil
}

// LinstorArgs builds kubectl exec argv running a fixed linstor read command.
func (s *Service) LinstorArgs(in LinstorInput) ([]string, error) {
	argv, err := s.kubectlBase(in.Context)
	if err != nil {
		return nil, err
	}
	var sub []string
	switch in.Command {
	case "resource_list":
		sub = []string{"r", "l"}
	case "volume_list":
		sub = []string{"v", "l"}
	case "node_list":
		sub = []string{"n", "l"}
		if in.Resource != "" {
			return nil, fmt.Errorf("resource filter is not supported for node_list")
		}
	default:
		return nil, fmt.Errorf("command must be one of resource_list, volume_list, node_list")
	}
	argv = append(argv, "exec", or(in.Target, defaultLinstorTarget), "--namespace="+or(in.Namespace, defaultLinstorNamespace))
	if in.Container != "" {
		argv = append(argv, "--container="+in.Container)
	}
	argv = append(argv, "--", "linstor", "--no-color")
	argv = append(argv, sub...)
	if in.Resource != "" {
		argv = append(argv, "-r", in.Resource)
	}
	return argv, nil
}

// RunKubectl guards and runs a kubectl argv and truncates the output.
func (s *Service) RunKubectl(ctx context.Context, argv []string, keepTail bool) (string, error) {
	if err := GuardKubectl(argv); err != nil {
		return "", err
	}
	out, err := s.Runner.Run(ctx, s.Cfg.Kubectl, argv)
	if err != nil {
		return "", err
	}
	return Truncate(out, s.Cfg.MaxBytes, keepTail), nil
}

// RunTalosctl guards and runs a talosctl argv; dmesgLines > 0 keeps only the
// last lines before truncation.
func (s *Service) RunTalosctl(ctx context.Context, argv []string, dmesgLines int) (string, error) {
	if err := GuardTalosctl(argv); err != nil {
		return "", err
	}
	out, err := s.Runner.Run(ctx, s.Cfg.Talosctl, argv)
	if err != nil {
		return "", err
	}
	if dmesgLines > 0 {
		out = []byte(LastLines(string(out), dmesgLines))
	}
	return Truncate(out, s.Cfg.MaxBytes, dmesgLines > 0), nil
}

// Tool entry points used by the MCP server.

// Get runs k8s_get.
func (s *Service) Get(ctx context.Context, in GetInput) (string, error) {
	argv, err := s.GetArgs(in)
	if err != nil {
		return "", err
	}
	return s.RunKubectl(ctx, argv, false)
}

// Describe runs k8s_describe.
func (s *Service) Describe(ctx context.Context, in DescribeInput) (string, error) {
	argv, err := s.DescribeArgs(in)
	if err != nil {
		return "", err
	}
	return s.RunKubectl(ctx, argv, false)
}

// Logs runs k8s_logs.
func (s *Service) Logs(ctx context.Context, in LogsInput) (string, error) {
	argv, err := s.LogsArgs(in)
	if err != nil {
		return "", err
	}
	return s.RunKubectl(ctx, argv, true)
}

// Events runs k8s_events.
func (s *Service) Events(ctx context.Context, in EventsInput) (string, error) {
	argv, err := s.EventsArgs(in)
	if err != nil {
		return "", err
	}
	return s.RunKubectl(ctx, argv, true)
}

// Top runs k8s_top.
func (s *Service) Top(ctx context.Context, in TopInput) (string, error) {
	argv, err := s.TopArgs(in)
	if err != nil {
		return "", err
	}
	return s.RunKubectl(ctx, argv, false)
}

// APIResources runs k8s_api_resources.
func (s *Service) APIResources(ctx context.Context, in APIResourcesInput) (string, error) {
	argv, err := s.APIResourcesArgs(in)
	if err != nil {
		return "", err
	}
	return s.RunKubectl(ctx, argv, false)
}

// NodeDiag runs node_diag.
func (s *Service) NodeDiag(ctx context.Context, in NodeDiagInput) (string, error) {
	argv, err := s.NodeDiagArgs(in)
	if err != nil {
		return "", err
	}
	n := 0
	if in.Command == "dmesg" {
		if n, err = lines(in.Lines, defaultDmesgLines); err != nil {
			return "", err
		}
	}
	return s.RunTalosctl(ctx, argv, n)
}

// EtcdStatus runs etcd_status, discovering the etcd pod when none is given.
func (s *Service) EtcdStatus(ctx context.Context, in EtcdInput) (string, error) {
	pod := in.Pod
	if pod == "" {
		argv, err := s.EtcdDiscoverArgs(in)
		if err != nil {
			return "", err
		}
		out, err := s.RunKubectl(ctx, argv, false)
		if err != nil {
			return "", err
		}
		first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
		pod = strings.TrimSpace(first)
		if pod == "" {
			return "", fmt.Errorf("no running pod with label component=etcd in namespace %s; on Talos use node_diag etcd_status", or(in.Namespace, defaultEtcdNamespace))
		}
	}
	argv, err := s.EtcdArgs(in, pod)
	if err != nil {
		return "", err
	}
	return s.RunKubectl(ctx, argv, false)
}

// LinstorStatus runs linstor_status.
// linstorNamespaces are tried in order when the caller does not name the
// controller namespace: upstream Piraeus first, then Cozystack.
var linstorNamespaces = []string{defaultLinstorNamespace, "cozy-linstor"}

// LinstorStatus runs a read-only linstor command in the controller pod,
// finding the controller namespace when the caller does not name it.
func (s *Service) LinstorStatus(ctx context.Context, in LinstorInput) (string, error) {
	if in.Namespace != "" {
		return s.linstorStatusIn(ctx, in)
	}
	var lastErr error
	for _, ns := range linstorNamespaces {
		in.Namespace = ns
		out, err := s.linstorStatusIn(ctx, in)
		if err == nil {
			return out, nil
		}
		lastErr = err
		if !isNotFound(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("LINSTOR controller not found in %v; pass namespace explicitly: %w", linstorNamespaces, lastErr)
}

func (s *Service) linstorStatusIn(ctx context.Context, in LinstorInput) (string, error) {
	argv, err := s.LinstorArgs(in)
	if err != nil {
		return "", err
	}
	return s.RunKubectl(ctx, argv, false)
}

func isNotFound(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "notfound") || strings.Contains(msg, "not found")
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
