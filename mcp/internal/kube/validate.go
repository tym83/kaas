package kube

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	// Kubeconfig and talosconfig context names: allow ARNs and user@cluster.
	contextRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@:/+-]{0,252}$`)
	// Object, namespace, container and node names.
	nameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._:-]{0,251}[A-Za-z0-9])?$`)
	// Resource type: plural, singular, short name or resource.version.group.
	resourceRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9.-]{0,252}$`)
	// Label and field selectors: keys, values, operators and set syntax.
	selectorRe = regexp.MustCompile(`^[A-Za-z0-9._/=!,() -]{1,512}$`)
	durationRe = regexp.MustCompile(`^[0-9]{1,6}[smh]$`)
	absPathRe  = regexp.MustCompile(`^/[A-Za-z0-9._/-]{1,255}$`)
	endpointRe = regexp.MustCompile(`^https?://[A-Za-z0-9.:\[\]-]{1,253}$`)
	groupRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,252})?$`)
)

// forbiddenResourceWords are refused anywhere in a resource type. Secrets
// (including legacy service account token secrets, SealedSecrets,
// ExternalSecrets, SecretStores) and token APIs are never read.
var forbiddenResourceWords = []string{"secret", "token"}

func validateName(kind, v string) error {
	if !nameRe.MatchString(v) {
		return fmt.Errorf("invalid %s %q", kind, v)
	}
	return nil
}

func validateContext(v string) error {
	if !contextRe.MatchString(v) {
		return fmt.Errorf("invalid context %q", v)
	}
	return nil
}

func validateSelector(kind, v string) error {
	if !selectorRe.MatchString(v) {
		return fmt.Errorf("invalid %s %q", kind, v)
	}
	return nil
}

func validateAbsPath(kind, v string) error {
	if !absPathRe.MatchString(v) || strings.Contains(v, "..") {
		return fmt.Errorf("invalid %s %q: must be an absolute path", kind, v)
	}
	return nil
}

// CheckResourceType refuses a single resource type that is malformed or
// names Secrets or tokens in any form.
func CheckResourceType(t string) error {
	if !resourceRe.MatchString(t) {
		return fmt.Errorf("invalid resource type %q", t)
	}
	lower := strings.ToLower(t)
	for _, w := range forbiddenResourceWords {
		if strings.Contains(lower, w) {
			return fmt.Errorf("refused: %q looks like a Secret or token resource; kaas-mcp never reads Secrets", t)
		}
	}
	return nil
}

// CheckResourceArg validates a kubectl resource argument: a comma-separated
// list of types ("pods,svc") or a single type/name ("deploy/web").
func CheckResourceArg(arg string) error {
	if arg == "" {
		return fmt.Errorf("resource is required")
	}
	if typ, name, ok := strings.Cut(arg, "/"); ok {
		if err := CheckResourceType(typ); err != nil {
			return err
		}
		return validateName("name", name)
	}
	for _, t := range strings.Split(arg, ",") {
		if err := CheckResourceType(t); err != nil {
			return err
		}
	}
	return nil
}
