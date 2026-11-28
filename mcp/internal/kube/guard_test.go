package kube

import (
	"errors"
	"strings"
	"testing"
)

func TestGuardKubectlAllows(t *testing.T) {
	ok := [][]string{
		{"--context=prod", "get", "pods", "--namespace=a", "--output=wide"},
		{"--context=arn:aws:eks:eu-central-1:123:cluster/prod", "--kubeconfig=/k", "get", "nodes", "--output=name"},
		{"--context=prod", "describe", "node", "n1"},
		{"--context=prod", "logs", "deploy/web", "--tail=200", "--previous"},
		{"--context=prod", "events", "--all-namespaces", "--types=Warning"},
		{"--context=prod", "top", "node", "--sort-by=cpu"},
		{"--context=prod", "api-resources", "--output=wide"},
		{"--context=prod", "exec", "etcd-cp-1", "--namespace=kube-system", "--container=etcd", "--", "etcdctl",
			"--endpoints=https://127.0.0.1:2379", "--cacert=/a/ca.crt", "--cert=/a/c.crt", "--key=/a/c.key", "--write-out=table", "member", "list"},
		{"--context=prod", "exec", "deploy/linstor-controller", "--namespace=x", "--", "linstor", "n", "l"},
	}
	for _, argv := range ok {
		if err := GuardKubectl(argv); err != nil {
			t.Errorf("%q: unexpected refusal: %v", argv, err)
		}
	}
}

func TestGuardKubectlVerbAllowlist(t *testing.T) {
	for _, verb := range []string{
		"delete", "apply", "create", "patch", "edit", "replace", "scale", "label", "annotate", "cordon", "drain",
		"taint", "rollout", "set", "cp", "port-forward", "proxy", "attach", "run", "debug", "auth", "certificate",
		"config", "plugin", "auth", "wait",
	} {
		if err := GuardKubectl([]string{"--context=prod", verb, "pods"}); err == nil {
			t.Errorf("verb %q: expected refusal", verb)
		}
	}
}

func TestGuardKubectlContextRequired(t *testing.T) {
	for _, argv := range [][]string{
		{},
		{"get", "pods"},
		{"--context=", "get", "pods"},
		{"--namespace=a", "--context=prod", "get", "pods"},
	} {
		if err := GuardKubectl(argv); !errors.Is(err, ErrNoContext) {
			t.Errorf("%q: err = %v, want ErrNoContext", argv, err)
		}
	}
}

func TestGuardKubectlRefuses(t *testing.T) {
	bad := map[string][]string{
		"secret":             {"--context=p", "get", "secrets"},
		"secret type/name":   {"--context=p", "get", "secret/x"},
		"secret in list":     {"--context=p", "get", "cm,secret"},
		"describe secret":    {"--context=p", "describe", "secret", "x"},
		"raw":                {"--context=p", "get", "--raw=/api/v1/namespaces/a/secrets"},
		"short output":       {"--context=p", "get", "pods", "-o", "yaml"},
		"jsonpath":           {"--context=p", "get", "pods", "--output=jsonpath={..}"},
		"go-template":        {"--context=p", "get", "pods", "--output=go-template={{.}}"},
		"watch":              {"--context=p", "get", "pods", "--watch"},
		"follow":             {"--context=p", "logs", "x", "--follow"},
		"as impersonation":   {"--context=p", "get", "pods", "--as=system:admin"},
		"server override":    {"--context=p", "--server=https://evil", "get", "pods"},
		"token flag":         {"--context=p", "--token=abc", "get", "pods"},
		"double dash on get": {"--context=p", "get", "pods", "--", "x"},
		"exec shell":         {"--context=p", "exec", "web", "--", "sh", "-c", "cat /etc/shadow"},
		"exec stdin":         {"--context=p", "exec", "web", "--stdin", "--", "linstor", "r", "l"},
		"exec without dash":  {"--context=p", "exec", "web"},
		"etcdctl put":        {"--context=p", "exec", "e", "--", "etcdctl", "put", "a", "b"},
		"etcdctl del":        {"--context=p", "exec", "e", "--", "etcdctl", "del", "--prefix", "/"},
		"etcdctl snapshot":   {"--context=p", "exec", "e", "--", "etcdctl", "snapshot", "save", "/tmp/x"},
		"etcdctl get keys":   {"--context=p", "exec", "e", "--", "etcdctl", "get", "/registry/secrets", "--prefix"},
		"etcdctl member rm":  {"--context=p", "exec", "e", "--", "etcdctl", "member", "remove", "abc"},
		"etcdctl bad flag":   {"--context=p", "exec", "e", "--", "etcdctl", "--user=root:x", "member", "list"},
		"etcdctl json":       {"--context=p", "exec", "e", "--", "etcdctl", "--write-out=json", "member", "list"},
		"linstor delete":     {"--context=p", "exec", "c", "--", "linstor", "r", "d", "node", "res"},
		"linstor node lost":  {"--context=p", "exec", "c", "--", "linstor", "node", "lost", "n1"},
		"linstor extra":      {"--context=p", "exec", "c", "--", "linstor", "r", "l", "&&", "rm"},
		"top bad kind":       {"--context=p", "top", "secrets"},
		"positional flag":    {"--context=p", "get", "pods", "a", "b"},
	}
	for name, argv := range bad {
		if err := GuardKubectl(argv); err == nil {
			t.Errorf("%s: expected refusal for %q", name, argv)
		}
	}
}

func TestGuardTalosctl(t *testing.T) {
	ok := [][]string{
		{"--context=t", "--nodes=10.0.0.1", "get", "members"},
		{"--context=t", "--talosconfig=/x", "--nodes=a,b", "service"},
		{"--context=t", "--nodes=a", "service", "etcd"},
		{"--context=t", "--nodes=a", "dmesg"},
		{"--context=t", "--nodes=a", "etcd", "status"},
	}
	for _, argv := range ok {
		if err := GuardTalosctl(argv); err != nil {
			t.Errorf("%q: unexpected refusal: %v", argv, err)
		}
	}
	bad := [][]string{
		{"--nodes=a", "get", "members"},
		{"--context=t", "get", "members"},
		{"--context=t", "--nodes=a", "reboot"},
		{"--context=t", "--nodes=a", "reset"},
		{"--context=t", "--nodes=a", "service", "etcd", "restart"},
		{"--context=t", "--nodes=a", "service", "stop"},
		{"--context=t", "--nodes=a", "dmesg", "--follow"},
		{"--context=t", "--nodes=a", "etcd", "remove-member", "x"},
		{"--context=t", "--nodes=a", "etcd", "snapshot", "db"},
		{"--context=t", "--nodes=a", "get", "secrets"},
		{"--context=t", "--nodes=a", "read", "/var/lib/etcd"},
		{"--context=t", "--nodes=a", "apply-config", "-f", "x"},
		{"--context=t", "--insecure", "--nodes=a", "get", "members"},
	}
	for _, argv := range bad {
		if err := GuardTalosctl(argv); err == nil {
			t.Errorf("%q: expected refusal", argv)
		}
	}
}

func TestTruncate(t *testing.T) {
	if got := Truncate([]byte("short"), 10, false); got != "short" {
		t.Fatalf("short output changed: %q", got)
	}
	head := Truncate([]byte(strings.Repeat("a", 100)), 10, false)
	if !strings.HasPrefix(head, strings.Repeat("a", 10)+"\n") || strings.Contains(head, strings.Repeat("a", 11)) {
		t.Fatalf("head: %q", head)
	}
	if !strings.Contains(head, "first 10 of 100 bytes") {
		t.Fatalf("head note missing: %q", head)
	}
	tail := Truncate([]byte(strings.Repeat("a", 90)+strings.Repeat("b", 10)), 10, true)
	if !strings.HasSuffix(tail, "\n"+strings.Repeat("b", 10)) || !strings.Contains(tail, "last 10 of 100 bytes") {
		t.Fatalf("tail: %q", tail)
	}
	// Never split a multi-byte rune.
	utf := Truncate([]byte(strings.Repeat("ж", 10)), 5, false)
	if !strings.HasPrefix(utf, "жж\n") {
		t.Fatalf("utf8 head: %q", utf)
	}
	utfTail := Truncate([]byte(strings.Repeat("ж", 10)), 5, true)
	if !strings.HasSuffix(utfTail, "\nжж") {
		t.Fatalf("utf8 tail: %q", utfTail)
	}
	if DefaultMaxBytes != 65536 {
		t.Fatalf("DefaultMaxBytes = %d, want 64 KiB", DefaultMaxBytes)
	}
}

func TestLastLines(t *testing.T) {
	if got := LastLines("a\nb\nc\n", 2); got != "b\nc\n" {
		t.Fatalf("got %q", got)
	}
	if got := LastLines("a\nb\n", 5); got != "a\nb\n" {
		t.Fatalf("got %q", got)
	}
}
