package config_test

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type netpolPeer struct {
	PodSelector       *labelSelector `yaml:"podSelector"`
	NamespaceSelector *labelSelector `yaml:"namespaceSelector"`
	IPBlock           *struct {
		CIDR string `yaml:"cidr"`
	} `yaml:"ipBlock"`
}

type netpolPort struct {
	Protocol string `yaml:"protocol"`
	Port     any    `yaml:"port"`
}

type netpolRule struct {
	From  []netpolPeer `yaml:"from"`
	To    []netpolPeer `yaml:"to"`
	Ports []netpolPort `yaml:"ports"`
}

type networkPolicyFile struct {
	Spec struct {
		PodSelector labelSelector `yaml:"podSelector"`
		PolicyTypes []string      `yaml:"policyTypes"`
		Ingress     []netpolRule  `yaml:"ingress"`
		Egress      []netpolRule  `yaml:"egress"`
	} `yaml:"spec"`
}

func networkPolicy(t *testing.T) networkPolicyFile {
	t.Helper()

	var np networkPolicyFile
	manifest(t, "networkpolicy.yaml", &np)

	return np
}

func (p netpolPort) protocol() string {
	if p.Protocol == "" {
		return "TCP"
	}
	return p.Protocol
}

func peerSelectsEverything(p netpolPeer) bool {
	if p.IPBlock != nil {
		_, n, err := net.ParseCIDR(p.IPBlock.CIDR)
		if err != nil {
			return false
		}
		ones, _ := n.Mask.Size()
		return ones == 0
	}

	anyPod := p.PodSelector == nil || len(p.PodSelector.MatchLabels) == 0
	if p.NamespaceSelector != nil {
		return len(p.NamespaceSelector.MatchLabels) == 0 && anyPod
	}
	return anyPod
}

type containerPort = struct {
	Name          string `yaml:"name"`
	ContainerPort int    `yaml:"containerPort"`
}

func resolvePort(ports []containerPort, port any) (int, bool) {
	for _, p := range ports {
		switch v := port.(type) {
		case int:
			if p.ContainerPort == v {
				return v, true
			}
		case string:
			if p.Name == v {
				return p.ContainerPort, true
			}
		}
	}
	return 0, false
}

func egressAllows(rules []netpolRule, protocol string, port int) bool {
	for _, r := range rules {
		if len(r.Ports) == 0 {
			return true
		}
		for _, p := range r.Ports {
			if n, ok := p.Port.(int); ok && n == port && p.protocol() == protocol {
				return true
			}
		}
	}
	return false
}

func TestTheNetworkPolicySelectsTheDeploymentsPods(t *testing.T) {
	selector := networkPolicy(t).Spec.PodSelector.MatchLabels
	labels := podSpec(t).Spec.Template.Metadata.Labels

	if len(selector) == 0 {
		t.Fatal("networkpolicy.yaml has an empty podSelector: it isolates every pod in the " +
			"namespace, other services included, with rules written for this one")
	}
	for k, v := range selector {
		if labels[k] != v {
			t.Errorf("podSelector %s=%s, but the pod template carries %s=%q: the policy "+
				"selects nothing, so the pods run unrestricted and nothing reports it",
				k, v, k, labels[k])
		}
	}
}

func TestTheNetworkPolicyIsolatesBothDirections(t *testing.T) {
	types := networkPolicy(t).Spec.PolicyTypes

	for _, want := range []string{"Ingress", "Egress"} {
		if !slices.Contains(types, want) {
			t.Errorf("policyTypes = %v lacks %s: that direction stays open to everything, "+
				"whatever rules the file lists for it", types, want)
		}
	}
}

func TestNoNetworkPolicyRuleAllowsEverything(t *testing.T) {
	spec := networkPolicy(t).Spec

	for i, r := range spec.Ingress {
		if len(r.From) == 0 {
			t.Errorf("ingress[%d] has no from: it admits every source, in the cluster and "+
				"outside it", i)
		}
		for _, p := range r.From {
			if peerSelectsEverything(p) {
				t.Errorf("ingress[%d] has a peer with empty selectors or a /0 ipBlock: it "+
					"admits everything that peer type can name, not the gateway", i)
			}
		}
	}

	for i, r := range spec.Egress {
		if len(r.Ports) > 0 {
			continue
		}
		if len(r.To) == 0 {
			t.Errorf("egress[%d] has neither to nor ports: every destination on every port, "+
				"the same as having no egress policy", i)
			continue
		}
		for _, p := range r.To {
			if peerSelectsEverything(p) {
				t.Errorf("egress[%d] reaches a peer with empty selectors or a /0 ipBlock on "+
					"every port: an open door dressed as a rule", i)
			}
		}
	}
}

func TestEveryIngressPortIsAContainerPort(t *testing.T) {
	container := podSpec(t).Spec.Template.Spec.Containers[0]

	for i, r := range networkPolicy(t).Spec.Ingress {
		if len(r.Ports) == 0 {
			t.Errorf("ingress[%d] lists no ports: every port the pod opens, admin and pprof "+
				"included, is reachable from its peers", i)
		}
		for _, p := range r.Ports {
			if _, ok := resolvePort(container.Ports, p.Port); !ok {
				t.Errorf("ingress[%d] allows port %v, which container %q does not declare: "+
					"the rule admits nothing, and the port it was meant for stays closed",
					i, p.Port, container.Name)
			}
		}
	}
}

func TestTheGatewayCanReachTheServicePort(t *testing.T) {
	container := podSpec(t).Spec.Template.Spec.Containers[0]

	var svc serviceFile
	manifest(t, "service.yaml", &svc)

	var namespaces []string
	for _, route := range objectsOfKind(deployObjects(t), "HTTPRoute") {
		for _, ref := range route.Spec.ParentRefs {
			namespaces = append(namespaces, ref.Namespace)
		}
	}
	if len(namespaces) == 0 {
		t.Fatal("no HTTPRoute parentRef names a namespace: there is no gateway to admit")
	}

	ingress := networkPolicy(t).Spec.Ingress
	for _, sp := range svc.Spec.Ports {
		target, ok := resolvePort(container.Ports, sp.TargetPort)
		if !ok {
			t.Errorf("service port %q targets %v, which the container does not declare",
				sp.Name, sp.TargetPort)
			continue
		}

		for _, ns := range namespaces {
			if !ingressAdmits(ingress, container.Ports, ns, target) {
				t.Errorf("no ingress rule admits namespace %q on port %d: the gateway the "+
					"HTTPRoute attaches to is dropped at the pod, so every request through "+
					"it times out while the pods report Ready", ns, target)
			}
		}
	}
}

func ingressAdmits(rules []netpolRule, ports []containerPort, namespace string, port int) bool {
	for _, r := range rules {
		fromGateway := slices.ContainsFunc(r.From, func(p netpolPeer) bool {
			return p.NamespaceSelector != nil &&
				p.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] == namespace
		})
		if !fromGateway {
			continue
		}
		for _, p := range r.Ports {
			if n, ok := resolvePort(ports, p.Port); ok && n == port && p.protocol() == "TCP" {
				return true
			}
		}
	}
	return false
}

var configPlaceholder = regexp.MustCompile(`<[^>]+>`)

func dependencyPorts(t *testing.T, file string, data map[string]string) map[string]int {
	t.Helper()

	out := map[string]int{}
	for key, value := range data {
		if value == "" || key == "ADMIN_PORT" {
			continue
		}

		var port string
		switch {
		case strings.HasSuffix(key, "_PORT"):
			port = value
		case strings.HasSuffix(key, "_URL"), strings.HasSuffix(key, "_ENDPOINT"):
			clean := configPlaceholder.ReplaceAllString(value, "placeholder")
			if !strings.Contains(clean, "://") {
				clean = "tcp://" + clean
			}
			u, err := url.Parse(clean)
			if err != nil {
				if !configPlaceholder.MatchString(value) {
					t.Errorf("%s: %s = %q does not parse as an address: %v", file, key, value, err)
				}
				continue
			}
			port = u.Port()
			if port == "" {
				switch u.Scheme {
				case "https":
					port = "443"
				case "http":
					port = "80"
				}
			}
		default:
			continue
		}

		n, err := strconv.Atoi(port)
		if err != nil {
			continue
		}
		out[key] = n
	}

	return out
}

func TestEgressReachesEveryConfiguredDependency(t *testing.T) {
	egress := networkPolicy(t).Spec.Egress
	local, _ := localConfig(t)

	for _, f := range []struct {
		name string
		data map[string]string
	}{
		{"configmap.yaml.example", manifestConfigMap(t)},
		{"local/configmap.yaml", local},
	} {
		for key, port := range dependencyPorts(t, f.name, f.data) {
			if !egressAllows(egress, "TCP", port) {
				t.Errorf("%s: %s points at port %d, which no egress rule allows: the SYN is "+
					"dropped, so the dial hangs until its timeout instead of failing fast, "+
					"and a dependency read at boot keeps the pod from ever going Ready",
					f.name, key, port)
			}
		}
	}
}

func TestEgressAllowsDNSOverBothProtocols(t *testing.T) {
	egress := networkPolicy(t).Spec.Egress

	for _, protocol := range []string{"UDP", "TCP"} {
		if !egressAllows(egress, protocol, 53) {
			t.Errorf("no egress rule allows %s 53: resolvers fall back to TCP when an answer "+
				"is truncated, and without either every Service name the app dials fails to "+
				"resolve", protocol)
		}
	}
}
