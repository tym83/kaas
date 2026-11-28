package kube

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

type call struct {
	binary string
	argv   []string
}

type fakeRunner struct {
	calls []call
	out   map[string]string // keyed by the joined argv; default "ok"
}

func (f *fakeRunner) Run(_ context.Context, binary string, argv []string) ([]byte, error) {
	f.calls = append(f.calls, call{binary, slices.Clone(argv)})
	if o, ok := f.out[strings.Join(argv, " ")]; ok {
		return []byte(o), nil
	}
	return []byte("ok"), nil
}

func newSvc(cfg Config) (*Service, *fakeRunner) {
	r := &fakeRunner{out: map[string]string{}}
	return NewService(cfg, r), r
}

var pinned = Config{Context: "prod", TalosContext: "prod-talos"}

func boolPtr(b bool) *bool { return &b }

func TestToolsBuildExactArgv(t *testing.T) {
	tests := []struct {
		name   string
		cfg    Config
		run    func(*Service) (string, error)
		binary string
		want   []string
	}{
		{
			name: "get defaults to wide",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.Get(context.Background(), GetInput{Resource: "pods", Target: Target{Namespace: "payments"}})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "get", "pods", "--namespace=payments", "--output=wide"},
		},
		{
			name: "get with name, selectors and yaml, kubeconfig",
			cfg:  Config{Context: "prod", Kubeconfig: "/home/u/.kube/prod"},
			run: func(s *Service) (string, error) {
				return s.Get(context.Background(), GetInput{Resource: "deploy", Name: "web", Selector: "app=web,tier!=db", FieldSelector: "metadata.name=web", Output: "yaml", Target: Target{Namespace: "shop"}})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "--kubeconfig=/home/u/.kube/prod", "get", "deploy", "web", "--namespace=shop", "--selector=app=web,tier!=db", "--field-selector=metadata.name=web", "--output=yaml"},
		},
		{
			name: "get all namespaces with per-call context",
			cfg:  Config{},
			run: func(s *Service) (string, error) {
				return s.Get(context.Background(), GetInput{Resource: "pods", FieldSelector: "status.phase!=Running", Target: Target{Context: "staging", AllNamespaces: true}})
			},
			binary: "kubectl",
			want:   []string{"--context=staging", "get", "pods", "--all-namespaces", "--field-selector=status.phase!=Running", "--output=wide"},
		},
		{
			name: "describe",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.Describe(context.Background(), DescribeInput{Resource: "pod/web-0", Target: Target{Namespace: "shop"}})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "describe", "pod/web-0", "--namespace=shop"},
		},
		{
			name: "logs",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.Logs(context.Background(), LogsInput{Pod: "web-0", Namespace: "shop", Container: "app", Since: "10m", Previous: true})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "logs", "web-0", "--namespace=shop", "--container=app", "--tail=200", "--since=10m", "--previous"},
		},
		{
			name: "events for object",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.Events(context.Background(), EventsInput{For: "pod/web-0", Types: "Warning", Target: Target{Namespace: "shop"}})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "events", "--namespace=shop", "--for=pod/web-0", "--types=Warning"},
		},
		{
			name: "top pod",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.Top(context.Background(), TopInput{Kind: "pod", Containers: true, SortBy: "memory", Target: Target{AllNamespaces: true}})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "top", "pod", "--all-namespaces", "--containers", "--sort-by=memory"},
		},
		{
			name: "top node ignores namespace",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.Top(context.Background(), TopInput{Kind: "node", Target: Target{Namespace: "x"}})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "top", "node"},
		},
		{
			name: "api-resources",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.APIResources(context.Background(), APIResourcesInput{APIGroup: "storage.k8s.io", Namespaced: boolPtr(false)})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "api-resources", "--api-group=storage.k8s.io", "--namespaced=false", "--output=wide"},
		},
		{
			name: "node_diag members",
			cfg:  Config{Context: "prod", TalosContext: "prod-talos", Talosconfig: "/home/u/.talos/config"},
			run: func(s *Service) (string, error) {
				return s.NodeDiag(context.Background(), NodeDiagInput{Nodes: []string{"10.0.0.1"}, Command: "members"})
			},
			binary: "talosctl",
			want:   []string{"--context=prod-talos", "--talosconfig=/home/u/.talos/config", "--nodes=10.0.0.1", "get", "members"},
		},
		{
			name: "node_diag service",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.NodeDiag(context.Background(), NodeDiagInput{Nodes: []string{"10.0.0.1", "10.0.0.2"}, Command: "service", Service: "etcd"})
			},
			binary: "talosctl",
			want:   []string{"--context=prod-talos", "--nodes=10.0.0.1,10.0.0.2", "service", "etcd"},
		},
		{
			name: "node_diag dmesg never follows",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.NodeDiag(context.Background(), NodeDiagInput{Nodes: []string{"cp-1"}, Command: "dmesg"})
			},
			binary: "talosctl",
			want:   []string{"--context=prod-talos", "--nodes=cp-1", "dmesg"},
		},
		{
			name: "node_diag etcd status",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.NodeDiag(context.Background(), NodeDiagInput{Nodes: []string{"cp-1"}, Command: "etcd_status"})
			},
			binary: "talosctl",
			want:   []string{"--context=prod-talos", "--nodes=cp-1", "etcd", "status"},
		},
		{
			name: "etcd_status with explicit pod",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.EtcdStatus(context.Background(), EtcdInput{Pod: "etcd-cp-1", Command: "endpoint_status"})
			},
			binary: "kubectl",
			want: []string{"--context=prod", "exec", "etcd-cp-1", "--namespace=kube-system", "--container=etcd", "--",
				"etcdctl", "--endpoints=https://127.0.0.1:2379", "--cacert=/etc/kubernetes/pki/etcd/ca.crt",
				"--cert=/etc/kubernetes/pki/etcd/server.crt", "--key=/etc/kubernetes/pki/etcd/server.key",
				"--write-out=table", "endpoint", "status", "--cluster"},
		},
		{
			name: "linstor resource list for one resource",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.LinstorStatus(context.Background(), LinstorInput{Command: "resource_list", Resource: "pvc-123", Namespace: "cozy-linstor"})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "exec", "deploy/linstor-controller", "--namespace=cozy-linstor", "--", "linstor", "--no-color", "r", "l", "-r", "pvc-123"},
		},
		{
			name: "linstor volume list",
			cfg:  pinned,
			run: func(s *Service) (string, error) {
				return s.LinstorStatus(context.Background(), LinstorInput{Command: "volume_list"})
			},
			binary: "kubectl",
			want:   []string{"--context=prod", "exec", "deploy/linstor-controller", "--namespace=piraeus-datastore", "--", "linstor", "--no-color", "v", "l"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, r := newSvc(tt.cfg)
			if _, err := tt.run(s); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(r.calls) != 1 {
				t.Fatalf("calls = %d, want 1", len(r.calls))
			}
			if r.calls[0].binary != tt.binary {
				t.Errorf("binary = %q, want %q", r.calls[0].binary, tt.binary)
			}
			if !slices.Equal(r.calls[0].argv, tt.want) {
				t.Errorf("argv mismatch\n got: %q\nwant: %q", r.calls[0].argv, tt.want)
			}
		})
	}
}

func TestEtcdDiscoversPod(t *testing.T) {
	s, r := newSvc(pinned)
	r.out["--context=prod get pods --namespace=kube-system --selector=component=etcd --field-selector=status.phase=Running --output=name"] = "pod/etcd-cp-2\npod/etcd-cp-3\n"
	if _, err := s.EtcdStatus(context.Background(), EtcdInput{Command: "member_list"}); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(r.calls))
	}
	got := r.calls[1].argv
	if got[2] != "pod/etcd-cp-2" || !slices.Equal(got[len(got)-2:], []string{"member", "list"}) {
		t.Fatalf("unexpected exec argv %q", got)
	}
}

func TestContextRequired(t *testing.T) {
	s, r := newSvc(Config{})
	calls := map[string]func() (string, error){
		"get":      func() (string, error) { return s.Get(context.Background(), GetInput{Resource: "pods"}) },
		"describe": func() (string, error) { return s.Describe(context.Background(), DescribeInput{Resource: "pods"}) },
		"logs":     func() (string, error) { return s.Logs(context.Background(), LogsInput{Pod: "x"}) },
		"events":   func() (string, error) { return s.Events(context.Background(), EventsInput{}) },
		"top":      func() (string, error) { return s.Top(context.Background(), TopInput{Kind: "node"}) },
		"api":      func() (string, error) { return s.APIResources(context.Background(), APIResourcesInput{}) },
		"node": func() (string, error) {
			return s.NodeDiag(context.Background(), NodeDiagInput{Nodes: []string{"n1"}, Command: "dmesg"})
		},
		"etcd": func() (string, error) { return s.EtcdStatus(context.Background(), EtcdInput{Command: "member_list"}) },
		"linstor": func() (string, error) {
			return s.LinstorStatus(context.Background(), LinstorInput{Command: "node_list"})
		},
	}
	for name, fn := range calls {
		if _, err := fn(); !errors.Is(err, ErrNoContext) {
			t.Errorf("%s: err = %v, want ErrNoContext", name, err)
		}
	}
	if len(r.calls) != 0 {
		t.Fatalf("runner was called without a context: %v", r.calls)
	}
}

func TestPinnedContextCannotBeSwitched(t *testing.T) {
	s, r := newSvc(pinned)
	if _, err := s.Get(context.Background(), GetInput{Resource: "pods", Target: Target{Context: "other"}}); err == nil {
		t.Fatal("expected refusal when switching a pinned context")
	}
	if _, err := s.NodeDiag(context.Background(), NodeDiagInput{TalosContext: "other", Nodes: []string{"n"}, Command: "members"}); err == nil {
		t.Fatal("expected refusal when switching a pinned talos context")
	}
	if _, err := s.Get(context.Background(), GetInput{Resource: "pods", Target: Target{Context: "prod"}}); err != nil {
		t.Fatalf("same context must be accepted: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(r.calls))
	}
}

func TestSecretsRefused(t *testing.T) {
	s, r := newSvc(pinned)
	for _, res := range []string{
		"secret", "secrets", "Secret", "SECRETS", "secret/db-password", "secrets.v1.", "pods,secrets",
		"sealedsecrets.bitnami.com", "externalsecrets", "secretstores.external-secrets.io", "tokenreviews",
	} {
		if _, err := s.Get(context.Background(), GetInput{Resource: res}); err == nil {
			t.Errorf("get %q: expected refusal", res)
		}
		if _, err := s.Get(context.Background(), GetInput{Resource: res, Output: "yaml"}); err == nil {
			t.Errorf("get %q -o yaml: expected refusal", res)
		}
		if _, err := s.Describe(context.Background(), DescribeInput{Resource: res}); err == nil {
			t.Errorf("describe %q: expected refusal", res)
		}
	}
	if _, err := s.Events(context.Background(), EventsInput{For: "secret/x"}); err == nil {
		t.Error("events --for secret: expected refusal")
	}
	if _, err := s.Logs(context.Background(), LogsInput{Pod: "secret/x"}); err == nil {
		t.Error("logs secret/x: expected refusal")
	}
	if len(r.calls) != 0 {
		t.Fatalf("runner was called for a secret: %v", r.calls)
	}
	// A pod that merely has "secret" in its name is fine.
	if _, err := s.Get(context.Background(), GetInput{Resource: "pods", Name: "secret-store-0"}); err != nil {
		t.Fatalf("pod name containing secret must be allowed: %v", err)
	}
}

func TestInputValidation(t *testing.T) {
	s, r := newSvc(pinned)
	bad := map[string]func() (string, error){
		"output jsonpath": func() (string, error) {
			return s.Get(context.Background(), GetInput{Resource: "pods", Output: "jsonpath={.items}"})
		},
		"flag smuggling in resource": func() (string, error) { return s.Get(context.Background(), GetInput{Resource: "--raw=/api"}) },
		"flag smuggling in name":     func() (string, error) { return s.Get(context.Background(), GetInput{Resource: "pods", Name: "-oyaml"}) },
		"namespace injection": func() (string, error) {
			return s.Get(context.Background(), GetInput{Resource: "pods", Target: Target{Namespace: "a --all-namespaces"}})
		},
		"ns and all": func() (string, error) {
			return s.Get(context.Background(), GetInput{Resource: "pods", Target: Target{Namespace: "a", AllNamespaces: true}})
		},
		"logs tail too big": func() (string, error) { return s.Logs(context.Background(), LogsInput{Pod: "x", Tail: 100000}) },
		"logs bad since":    func() (string, error) { return s.Logs(context.Background(), LogsInput{Pod: "x", Since: "1d; rm"}) },
		"top bad kind":      func() (string, error) { return s.Top(context.Background(), TopInput{Kind: "secrets"}) },
		"talos restart": func() (string, error) {
			return s.NodeDiag(context.Background(), NodeDiagInput{Nodes: []string{"n"}, Command: "service", Service: "restart"})
		},
		"talos reboot": func() (string, error) {
			return s.NodeDiag(context.Background(), NodeDiagInput{Nodes: []string{"n"}, Command: "reboot"})
		},
		"talos no nodes": func() (string, error) { return s.NodeDiag(context.Background(), NodeDiagInput{Command: "members"}) },
		"etcd bad command": func() (string, error) {
			return s.EtcdStatus(context.Background(), EtcdInput{Pod: "etcd-0", Command: "snapshot_save"})
		},
		"etcd relative cert": func() (string, error) {
			return s.EtcdStatus(context.Background(), EtcdInput{Pod: "etcd-0", Command: "member_list", Cert: "../x"})
		},
		"etcd pod injection": func() (string, error) {
			return s.EtcdStatus(context.Background(), EtcdInput{Pod: "-it", Command: "member_list"})
		},
		"linstor bad command": func() (string, error) {
			return s.LinstorStatus(context.Background(), LinstorInput{Command: "resource_delete"})
		},
		"linstor bad resource": func() (string, error) {
			return s.LinstorStatus(context.Background(), LinstorInput{Command: "resource_list", Resource: "x;y"})
		},
	}
	for name, fn := range bad {
		if _, err := fn(); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if len(r.calls) != 0 {
		t.Fatalf("runner was called for invalid input: %v", r.calls)
	}
}

func TestOutputTruncatedByService(t *testing.T) {
	s, r := newSvc(Config{Context: "prod", MaxBytes: 10})
	r.out["--context=prod get pods --output=wide"] = strings.Repeat("a", 100)
	out, err := s.Get(context.Background(), GetInput{Resource: "pods"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, strings.Repeat("a", 10)+"\n[truncated: showing the first 10 of 100 bytes]") {
		t.Fatalf("unexpected output %q", out)
	}
}

func TestDmesgKeepsLastLines(t *testing.T) {
	s, r := newSvc(pinned)
	var b strings.Builder
	for i := range 1000 {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", i%3))
		b.WriteString("\n")
	}
	b.WriteString("LAST\n")
	r.out["--context=prod-talos --nodes=cp-1 dmesg"] = b.String()
	out, err := s.NodeDiag(context.Background(), NodeDiagInput{Nodes: []string{"cp-1"}, Command: "dmesg", Lines: 5})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out, "\n"); got != 5 || !strings.HasSuffix(out, "LAST\n") {
		t.Fatalf("got %d lines, out %q", got, out)
	}
}
