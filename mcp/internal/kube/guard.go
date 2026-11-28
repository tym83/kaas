// Package kube builds, guards and runs the read-only kubectl and talosctl
// commands behind the kaas-mcp tools.
//
// GuardKubectl and GuardTalosctl are the single choke point every command
// passes before it runs. The argument builders already produce safe argv; the
// guards re-check the final argv so that a bug in a builder cannot turn into a
// write, a Secret read or an arbitrary exec.
package kube

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrNoContext is returned when a command has no explicit --context.
var ErrNoContext = errors.New("refused: an explicit --context is required for every command")

// allowedVerbs is the kubectl verb allowlist.
var allowedVerbs = []string{"get", "describe", "logs", "events", "top", "api-resources", "exec"}

// kubectl flags allowed per verb, as names without the leading "--".
// Value flags must be passed as --name=value; bool flags as --name.
var (
	commonFlags = []string{"context", "kubeconfig", "namespace", "request-timeout"}
	verbFlags   = map[string][]string{
		"get":           {"all-namespaces", "selector", "field-selector", "output"},
		"describe":      {"all-namespaces", "selector", "show-events"},
		"logs":          {"tail", "since", "previous", "container", "timestamps"},
		"events":        {"all-namespaces", "for", "types"},
		"top":           {"all-namespaces", "selector", "containers", "sort-by"},
		"api-resources": {"api-group", "namespaced", "output"},
		"exec":          {"container"},
	}
	boolFlags     = []string{"all-namespaces", "previous", "timestamps", "containers"}
	outputFormats = []string{"wide", "yaml", "json", "name"}
	topKinds      = []string{"pod", "pods", "node", "nodes"}
)

// GuardKubectl validates a full kubectl argv (without the binary name).
func GuardKubectl(argv []string) error {
	if len(argv) == 0 || !strings.HasPrefix(argv[0], "--context=") || strings.TrimPrefix(argv[0], "--context=") == "" {
		return ErrNoContext
	}
	if err := validateContext(strings.TrimPrefix(argv[0], "--context=")); err != nil {
		return err
	}

	head, tail, hasDash := cutDoubleDash(argv)
	var verb string
	var positionals []string
	var flags [][2]string // name, value ("" for bool)
	for _, a := range head {
		if strings.HasPrefix(a, "-") {
			if !strings.HasPrefix(a, "--") {
				return fmt.Errorf("refused: short flag %q; only --name=value flags are allowed", a)
			}
			name, value, hasValue := strings.Cut(strings.TrimPrefix(a, "--"), "=")
			isBool := slices.Contains(boolFlags, name)
			if isBool == hasValue {
				return fmt.Errorf("refused: malformed flag %q", a)
			}
			flags = append(flags, [2]string{name, value})
			continue
		}
		if verb == "" {
			verb = a
			continue
		}
		positionals = append(positionals, a)
	}
	if !slices.Contains(allowedVerbs, verb) {
		return fmt.Errorf("refused: kubectl verb %q is not in the read-only allowlist %v", verb, allowedVerbs)
	}
	for _, f := range flags {
		if err := checkKubectlFlag(verb, f[0], f[1]); err != nil {
			return err
		}
	}
	if hasDash != (verb == "exec") {
		return fmt.Errorf("refused: \"--\" is only allowed for the fixed exec commands")
	}
	if err := checkPositionals(verb, positionals); err != nil {
		return err
	}
	if verb == "exec" {
		return checkExecCommand(tail)
	}
	return nil
}

func cutDoubleDash(argv []string) (head, tail []string, found bool) {
	i := slices.Index(argv, "--")
	if i < 0 {
		return argv, nil, false
	}
	return argv[:i], argv[i+1:], true
}

func checkKubectlFlag(verb, name, value string) error {
	if !slices.Contains(commonFlags, name) && !slices.Contains(verbFlags[verb], name) {
		return fmt.Errorf("refused: flag --%s is not allowed for kubectl %s", name, verb)
	}
	switch name {
	case "context":
		return validateContext(value)
	case "kubeconfig":
		if value == "" || strings.HasPrefix(value, "-") {
			return fmt.Errorf("invalid kubeconfig path %q", value)
		}
	case "namespace", "container":
		return validateName(name, value)
	case "selector", "field-selector":
		return validateSelector(name, value)
	case "output":
		if !slices.Contains(outputFormats, value) {
			return fmt.Errorf("refused: output format %q, allowed %v", value, outputFormats)
		}
	case "for":
		return CheckResourceArg(value)
	case "since", "request-timeout":
		if !durationRe.MatchString(value) {
			return fmt.Errorf("invalid duration %q", value)
		}
	case "tail":
		if !isSmallInt(value) {
			return fmt.Errorf("invalid tail %q", value)
		}
	case "types":
		for _, t := range strings.Split(value, ",") {
			if t != "Normal" && t != "Warning" {
				return fmt.Errorf("invalid event type %q", t)
			}
		}
	case "sort-by":
		if value != "cpu" && value != "memory" {
			return fmt.Errorf("invalid sort-by %q", value)
		}
	case "namespaced", "show-events":
		if value != "true" && value != "false" {
			return fmt.Errorf("invalid --%s %q", name, value)
		}
	case "api-group":
		if value != "" && !groupRe.MatchString(value) {
			return fmt.Errorf("invalid api group %q", value)
		}
	}
	return nil
}

func checkPositionals(verb string, pos []string) error {
	switch verb {
	case "get", "describe":
		if len(pos) == 0 || len(pos) > 2 {
			return fmt.Errorf("refused: kubectl %s takes a resource and an optional name", verb)
		}
		if err := CheckResourceArg(pos[0]); err != nil {
			return err
		}
		if len(pos) == 2 {
			if strings.Contains(pos[0], "/") {
				return fmt.Errorf("refused: name given twice")
			}
			return validateName("name", pos[1])
		}
	case "logs", "exec":
		if len(pos) != 1 {
			return fmt.Errorf("refused: kubectl %s takes exactly one pod", verb)
		}
		if strings.Contains(pos[0], "/") {
			return CheckResourceArg(pos[0])
		}
		return validateName("pod", pos[0])
	case "top":
		if len(pos) == 0 || len(pos) > 2 || !slices.Contains(topKinds, pos[0]) {
			return fmt.Errorf("refused: kubectl top takes pod|node and an optional name")
		}
		if len(pos) == 2 {
			return validateName("name", pos[1])
		}
	case "events", "api-resources":
		if len(pos) != 0 {
			return fmt.Errorf("refused: kubectl %s takes no positional arguments", verb)
		}
	}
	return nil
}

// Fixed exec commands. Nothing else can run inside a container.
var (
	etcdctlSubcommands = [][]string{
		{"endpoint", "status", "--cluster"},
		{"endpoint", "health", "--cluster"},
		{"member", "list"},
	}
	linstorSubcommands = [][]string{{"r", "l"}, {"v", "l"}, {"n", "l"}}
)

func checkExecCommand(cmd []string) error {
	if len(cmd) == 0 {
		return fmt.Errorf("refused: empty exec command")
	}
	switch cmd[0] {
	case "etcdctl":
		return checkEtcdctl(cmd[1:])
	case "linstor":
		return checkLinstor(cmd[1:])
	}
	return fmt.Errorf("refused: exec is only allowed for the fixed etcdctl and linstor read commands, got %q", cmd[0])
}

func checkEtcdctl(args []string) error {
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "--") && strings.Contains(args[i], "="); i++ {
		name, value, _ := strings.Cut(strings.TrimPrefix(args[i], "--"), "=")
		var err error
		switch name {
		case "endpoints":
			if !endpointRe.MatchString(value) {
				err = fmt.Errorf("invalid etcd endpoint %q", value)
			}
		case "cacert", "cert", "key":
			err = validateAbsPath(name, value)
		case "write-out":
			if value != "table" {
				err = fmt.Errorf("refused: etcdctl --write-out=%s", value)
			}
		default:
			err = fmt.Errorf("refused: etcdctl flag --%s", name)
		}
		if err != nil {
			return err
		}
	}
	for _, sub := range etcdctlSubcommands {
		if slices.Equal(args[i:], sub) {
			return nil
		}
	}
	return fmt.Errorf("refused: etcdctl %s is not one of the allowed read commands", strings.Join(args[i:], " "))
}

func checkLinstor(args []string) error {
	if len(args) > 0 && args[0] == "--no-color" {
		args = args[1:]
	}
	if len(args) < 2 || !slices.ContainsFunc(linstorSubcommands, func(s []string) bool { return slices.Equal(args[:2], s) }) {
		return fmt.Errorf("refused: linstor %s is not one of the allowed read commands (r l, v l, n l)", strings.Join(args, " "))
	}
	rest := args[2:]
	switch {
	case len(rest) == 0:
		return nil
	case len(rest) == 2 && rest[0] == "-r" && args[0] != "n":
		return validateName("linstor resource", rest[1])
	}
	return fmt.Errorf("refused: unexpected linstor arguments %v", rest)
}

// Talos read commands.
var talosCommands = [][]string{
	{"get", "members"},
	{"service"},
	{"dmesg"},
	{"etcd", "members"},
	{"etcd", "status"},
}

// GuardTalosctl validates a full talosctl argv (without the binary name).
func GuardTalosctl(argv []string) error {
	if len(argv) == 0 || !strings.HasPrefix(argv[0], "--context=") || strings.TrimPrefix(argv[0], "--context=") == "" {
		return ErrNoContext
	}
	if err := validateContext(strings.TrimPrefix(argv[0], "--context=")); err != nil {
		return err
	}
	i := 1
	sawNodes := false
	for ; i < len(argv) && strings.HasPrefix(argv[i], "-"); i++ {
		name, value, ok := strings.Cut(strings.TrimPrefix(argv[i], "--"), "=")
		if !ok || !strings.HasPrefix(argv[i], "--") {
			return fmt.Errorf("refused: malformed talosctl flag %q", argv[i])
		}
		switch name {
		case "talosconfig":
			if value == "" || strings.HasPrefix(value, "-") {
				return fmt.Errorf("invalid talosconfig path %q", value)
			}
		case "nodes":
			for _, n := range strings.Split(value, ",") {
				if err := validateName("node", n); err != nil {
					return err
				}
			}
			sawNodes = true
		default:
			return fmt.Errorf("refused: talosctl flag --%s", name)
		}
	}
	if !sawNodes {
		return fmt.Errorf("refused: talosctl needs explicit --nodes")
	}
	cmd := argv[i:]
	if len(cmd) == 2 && cmd[0] == "service" {
		// "service <id>" shows the status of one service; actions are refused.
		if slices.Contains([]string{"start", "stop", "restart"}, cmd[1]) {
			return fmt.Errorf("refused: talosctl service %s", cmd[1])
		}
		return validateName("service", cmd[1])
	}
	for _, c := range talosCommands {
		if slices.Equal(cmd, c) {
			return nil
		}
	}
	return fmt.Errorf("refused: talosctl %s is not one of the allowed read commands", strings.Join(cmd, " "))
}

func isSmallInt(s string) bool {
	if s == "" || len(s) > 6 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
