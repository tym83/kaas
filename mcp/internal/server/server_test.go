package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tym83/kaas/mcp/internal/kube"
)

type recorder struct{ argv [][]string }

func (r *recorder) Run(_ context.Context, _ string, argv []string) ([]byte, error) {
	r.argv = append(r.argv, slices.Clone(argv))
	return []byte("NAME READY\nweb-0 1/1\n"), nil
}

func connect(t *testing.T, cfg kube.Config) (*mcp.ClientSession, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := New(kube.NewService(cfg, rec), "test")
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, rec
}

func TestListsEverything(t *testing.T) {
	cs, _ := connect(t, kube.Config{Context: "prod"})
	ctx := context.Background()

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range tools.Tools {
		names = append(names, tl.Name)
		if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
			t.Errorf("tool %s is not annotated read-only", tl.Name)
		}
	}
	slices.Sort(names)
	want := []string{"etcd_status", "k8s_api_resources", "k8s_describe", "k8s_events", "k8s_get", "k8s_logs", "k8s_top", "linstor_status", "node_diag"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}

	prompts, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var pnames []string
	for _, p := range prompts.Prompts {
		pnames = append(pnames, p.Name)
	}
	slices.Sort(pnames)
	if !slices.Equal(pnames, []string{"kvaps_debug", "kvaps_postmortem", "kvaps_review"}) {
		t.Fatalf("prompts = %v", pnames)
	}

	res, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var uris []string
	for _, r := range res.Resources {
		uris = append(uris, r.URI)
	}
	for _, u := range []string{"kvaps://persona", "kvaps://references/etcd", "kvaps://references/drbd-linstor",
		"kvaps://references/stretched-cluster", "kvaps://references/controllers", "kvaps://references/pki",
		"kvaps://references/postmortem-template"} {
		if !slices.Contains(uris, u) {
			t.Errorf("resource %s missing (have %v)", u, uris)
		}
	}
}

func TestReadResourceAndPrompt(t *testing.T) {
	cs, _ := connect(t, kube.Config{Context: "prod"})
	ctx := context.Background()

	rr, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "kvaps://references/etcd"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Contents) != 1 || !strings.Contains(rr.Contents[0].Text, "member list vs endpoint status") {
		t.Fatalf("unexpected etcd resource: %+v", rr.Contents)
	}

	gp, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "kvaps_debug", Arguments: map[string]string{"symptom": "pods hang in ContainerCreating"}})
	if err != nil {
		t.Fatal(err)
	}
	txt := gp.Messages[0].Content.(*mcp.TextContent).Text
	for _, want := range []string{"# kvaps", "Safety ladder", "pods hang in ContainerCreating"} {
		if !strings.Contains(txt, want) {
			t.Errorf("prompt text misses %q", want)
		}
	}
	if strings.HasPrefix(txt, "---") {
		t.Error("prompt must not include frontmatter")
	}
}

func TestCallTool(t *testing.T) {
	cs, rec := connect(t, kube.Config{Context: "prod"})
	ctx := context.Background()

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "k8s_get", Arguments: map[string]any{"resource": "pods", "namespace": "payments"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %+v", res.Content)
	}
	if want := []string{"--context=prod", "get", "pods", "--namespace=payments", "--output=wide"}; len(rec.argv) != 1 || !slices.Equal(rec.argv[0], want) {
		t.Fatalf("argv = %q, want %q", rec.argv, want)
	}

	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "k8s_get", Arguments: map[string]any{"resource": "secrets", "output": "yaml"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "never reads Secrets") {
		t.Fatalf("expected secret refusal, got %+v", res.Content)
	}
	if len(rec.argv) != 1 {
		t.Fatalf("runner called for a secret: %q", rec.argv)
	}
}
