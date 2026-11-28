// Package server wires the kvaps persona, runbooks and read-only cluster tools
// into an MCP server.
package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tym83/kaas/mcp/internal/kube"
	"github.com/tym83/kaas/mcp/internal/persona"
)

// Name is the MCP implementation name.
const Name = "kaas-mcp"

// New builds the MCP server.
func New(svc *kube.Service, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: Name, Title: "kvaps as a service", Version: version}, &mcp.ServerOptions{
		Instructions: "kvaps: a virtual infrastructure engineer. Use the kvaps_* prompts for debugging, postmortems and reviews, " +
			"the kvaps://references/* resources as runbooks, and the read-only tools to inspect the cluster. " +
			"Tools never mutate the cluster, never read Secrets and always pass an explicit --context.",
	})
	addResources(s)
	addPrompts(s)
	addTools(s, svc)
	return s
}

// URI returns the resource URI of an embedded document.
func URI(d persona.Doc) string {
	if d.Name == "persona" {
		return "kvaps://persona"
	}
	return "kvaps://references/" + d.Name
}

func addResources(s *mcp.Server) {
	for _, d := range persona.Docs() {
		uri := URI(d)
		desc := "Runbook: " + d.Name
		if d.Name == "persona" {
			desc = "The kvaps persona: identity, debugging method, safety ladder, report formats, voice (SKILL.md)"
		}
		s.AddResource(&mcp.Resource{
			URI:         uri,
			Name:        d.Name,
			Title:       d.Path,
			Description: desc,
			MIMEType:    "text/markdown",
			Size:        int64(len(d.Text)),
		}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "text/markdown", Text: d.Text}}}, nil
		})
	}
}

type promptSpec struct {
	name, title, description, arg, argDescription, task string
}

var prompts = []promptSpec{
	{
		name:           "kvaps_debug",
		title:          "kvaps: debug a symptom",
		description:    "Debug an infrastructure symptom with the kvaps method: facts, map, signal mismatch, top-down through layers, read-only.",
		arg:            "symptom",
		argDescription: "What is broken, e.g. \"pods in payments hang in ContainerCreating\"",
		task: "Debug the symptom below with the method above. Start with facts and versions, then go top-down through the layers " +
			"using the read-only kaas tools. Show the evidence for every claim, mark hypotheses as hypotheses, and stop before any " +
			"mutation: propose it with commands, effect, blast radius and rollback, and wait for confirmation. " +
			"Use the kvaps://references/* runbooks when the symptom touches etcd, DRBD/LINSTOR, stretched clusters, controllers or PKI.",
	},
	{
		name:           "kvaps_postmortem",
		title:          "kvaps: write a postmortem",
		description:    "Turn incident notes into a blameless postmortem in the kvaps structure.",
		arg:            "notes",
		argDescription: "Incident notes: timeline, commands and outputs, what was done",
		task: "Write a blameless postmortem from the notes below, following kvaps://references/postmortem-template exactly. " +
			"Do not invent outputs, numbers or links: where the notes lack them, leave an explicit TODO. Root cause in one sentence " +
			"up front, or \"root cause not yet known\".",
	},
	{
		name:           "kvaps_review",
		title:          "kvaps: review a diff or design",
		description:    "Review a diff, chart, operator or design document the way kvaps would.",
		arg:            "diff_or_design",
		argDescription: "The diff, design document or architecture description to review",
		task: "Review the material below. Go point by point with > quotes, mark each point blocking or non-blocking, propose " +
			"concrete alternatives. Check it against the overall model: who owns each object and field, how many API calls at a " +
			"thousand objects, one source of truth, failure modes, upgrade path for existing installs. End with a verdict.",
	},
}

// PromptText renders a prompt for the given argument value.
func PromptText(p promptSpec, value string) string {
	var b strings.Builder
	b.WriteString(persona.Body())
	b.WriteString("\n\n## Task\n\n")
	b.WriteString(p.task)
	fmt.Fprintf(&b, "\n\n## %s\n\n%s\n", p.arg, value)
	return b.String()
}

func addPrompts(s *mcp.Server) {
	for _, p := range prompts {
		s.AddPrompt(&mcp.Prompt{
			Name:        p.name,
			Title:       p.title,
			Description: p.description,
			Arguments:   []*mcp.PromptArgument{{Name: p.arg, Description: p.argDescription, Required: true}},
		}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			value := strings.TrimSpace(req.Params.Arguments[p.arg])
			if value == "" {
				return nil, fmt.Errorf("argument %q is required", p.arg)
			}
			return &mcp.GetPromptResult{
				Description: p.description,
				Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: PromptText(p, value)}}},
			}, nil
		})
	}
}

func readOnly(title string) *mcp.ToolAnnotations {
	f := false
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: &f}
}

func text(out string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}
}

// handler adapts a Service method to a typed MCP tool handler. Errors become
// tool errors (IsError) so the model sees the refusal reason.
func handler[In any](fn func(context.Context, In) (string, error)) mcp.ToolHandlerFor[In, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		out, err := fn(ctx, in)
		if err != nil {
			return nil, nil, err
		}
		return text(out), nil, nil
	}
}

func addTools(s *mcp.Server, svc *kube.Service) {
	mcp.AddTool(s, &mcp.Tool{Name: "k8s_get", Annotations: readOnly("kubectl get"),
		Description: "kubectl get (read-only). Secrets are refused. Output wide by default; yaml, json or name on request."},
		handler(svc.Get))
	mcp.AddTool(s, &mcp.Tool{Name: "k8s_describe", Annotations: readOnly("kubectl describe"),
		Description: "kubectl describe (read-only): conditions, events, owner references. Secrets are refused."},
		handler(svc.Describe))
	mcp.AddTool(s, &mcp.Tool{Name: "k8s_logs", Annotations: readOnly("kubectl logs"),
		Description: "kubectl logs without follow: last lines of a pod or workload, optionally of the previous container."},
		handler(svc.Logs))
	mcp.AddTool(s, &mcp.Tool{Name: "k8s_events", Annotations: readOnly("kubectl events"),
		Description: "kubectl events, optionally for one object (--for kind/name) and by type (Warning)."},
		handler(svc.Events))
	mcp.AddTool(s, &mcp.Tool{Name: "k8s_top", Annotations: readOnly("kubectl top"),
		Description: "kubectl top pod|node: CPU and memory from metrics-server."},
		handler(svc.Top))
	mcp.AddTool(s, &mcp.Tool{Name: "k8s_api_resources", Annotations: readOnly("kubectl api-resources"),
		Description: "kubectl api-resources -o wide: which kinds, groups and verbs the cluster serves."},
		handler(svc.APIResources))
	mcp.AddTool(s, &mcp.Tool{Name: "node_diag", Annotations: readOnly("talosctl read commands"),
		Description: "Talos node diagnostics via talosctl with explicit --context and --nodes: get members, service [id], " +
			"dmesg (last lines, no follow), etcd members, etcd status. Requires talosctl in PATH."},
		handler(svc.NodeDiag))
	mcp.AddTool(s, &mcp.Tool{Name: "etcd_status", Annotations: readOnly("etcdctl status"),
		Description: "etcdctl endpoint status --cluster, endpoint health --cluster or member list, run via kubectl exec in an " +
			"etcd pod (kubeadm layout by default). No other exec is possible. On Talos use node_diag."},
		handler(svc.EtcdStatus))
	mcp.AddTool(s, &mcp.Tool{Name: "linstor_status", Annotations: readOnly("linstor status"),
		Description: "linstor r l, v l or n l via kubectl exec into the LINSTOR controller. No other exec is possible."},
		handler(svc.LinstorStatus))
}
