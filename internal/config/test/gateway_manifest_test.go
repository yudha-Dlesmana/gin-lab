package config_test

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"go.yaml.in/yaml/v3"
)

// sourceCriterion fields are pointers because Traefik branches on presence, not value:
// `ipStrategy: {}` and an absent ipStrategy behave differently for inFlightReq.
type sourceCriterion struct {
	IPStrategy        *struct{} `yaml:"ipStrategy"`
	RequestHost       bool      `yaml:"requestHost"`
	RequestHeaderName string    `yaml:"requestHeaderName"`
}

type gatewayObject struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		Name string `yaml:"name"`
	} `yaml:"metadata"`
	Spec struct {
		RateLimit *struct {
			SourceCriterion *sourceCriterion `yaml:"sourceCriterion"`
		} `yaml:"rateLimit"`
		InFlightReq *struct {
			SourceCriterion *sourceCriterion `yaml:"sourceCriterion"`
		} `yaml:"inFlightReq"`
		ParentRefs []struct {
			Name      string `yaml:"name"`
			Namespace string `yaml:"namespace"`
		} `yaml:"parentRefs"`
		Rules []struct {
			Filters []struct {
				Type         string `yaml:"type"`
				ExtensionRef *struct {
					Group string `yaml:"group"`
					Kind  string `yaml:"kind"`
					Name  string `yaml:"name"`
				} `yaml:"extensionRef"`
			} `yaml:"filters"`
			BackendRefs []struct {
				Name string `yaml:"name"`
				Port int    `yaml:"port"`
			} `yaml:"backendRefs"`
		} `yaml:"rules"`
		Ports []struct {
			Port int `yaml:"port"`
		} `yaml:"ports"`
	} `yaml:"spec"`
}

type traefikValues struct {
	Ports struct {
		Web struct {
			HostPort *int `yaml:"hostPort"`
		} `yaml:"web"`
	} `yaml:"ports"`
	NodeSelector   map[string]string `yaml:"nodeSelector"`
	UpdateStrategy struct {
		RollingUpdate struct {
			MaxSurge *int `yaml:"maxSurge"`
		} `yaml:"rollingUpdate"`
	} `yaml:"updateStrategy"`
}

type kindConfig struct {
	Nodes []struct {
		Role              string            `yaml:"role"`
		Labels            map[string]string `yaml:"labels"`
		ExtraPortMappings []struct {
			ContainerPort int `yaml:"containerPort"`
		} `yaml:"extraPortMappings"`
	} `yaml:"nodes"`
}

// deployObjects decodes every document in every file directly under deploy/, the same set
// `kubectl apply -f deploy/` sends. The route and its middlewares share one file, so manifest()
// — which reads only the first document — would see the first middleware and nothing else.
func deployObjects(t *testing.T) []gatewayObject {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(moduleRoot(t), "deploy", "*.yaml"))
	if err != nil {
		t.Fatalf("glob deploy: %v", err)
	}

	var out []gatewayObject
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}

		dec := yaml.NewDecoder(bytes.NewReader(raw))
		for {
			var obj gatewayObject
			err := dec.Decode(&obj)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			if obj.Kind != "" {
				out = append(out, obj)
			}
		}
	}

	return out
}

func objectsOfKind(objs []gatewayObject, kind string) []gatewayObject {
	var out []gatewayObject
	for _, o := range objs {
		if o.Kind == kind {
			out = append(out, o)
		}
	}
	return out
}

func rootFile(t *testing.T, name string, out any) {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	if err := yaml.Unmarshal(raw, out); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
}

func TestTheRouteReachesTheService(t *testing.T) {
	objs := deployObjects(t)

	routes := objectsOfKind(objs, "HTTPRoute")
	if len(routes) == 0 {
		t.Fatal("deploy/ holds no HTTPRoute: nothing outside the cluster can reach the API")
	}

	services := map[string][]int{}
	for _, svc := range objectsOfKind(objs, "Service") {
		for _, p := range svc.Spec.Ports {
			services[svc.Metadata.Name] = append(services[svc.Metadata.Name], p.Port)
		}
	}

	for _, route := range routes {
		for _, rule := range route.Spec.Rules {
			for _, ref := range rule.BackendRefs {
				ports, ok := services[ref.Name]
				if !ok {
					t.Errorf("HTTPRoute %s sends traffic to Service %q, which deploy/ does not "+
						"define (have %v): the route is accepted but ResolvedRefs goes False and "+
						"every request gets an error from the gateway", route.Metadata.Name,
						ref.Name, slices.Sorted(maps.Keys(services)))
					continue
				}
				if !slices.Contains(ports, ref.Port) {
					t.Errorf("HTTPRoute %s targets %s:%d, but that Service exposes %v: a "+
						"backendRef port is the Service port, not the container port",
						route.Metadata.Name, ref.Name, ref.Port, ports)
				}
			}
		}
	}
}

// Traefik resolves an ExtensionRef to a name without checking that the Middleware exists, and a
// group it does not recognise fails the whole rule with a 500. Neither shows up in `kubectl apply`.
func TestEveryRouteFilterNamesAMiddlewareInDeploy(t *testing.T) {
	objs := deployObjects(t)

	middlewares := map[string]bool{}
	for _, mw := range objectsOfKind(objs, "Middleware") {
		middlewares[mw.Metadata.Name] = true
	}

	for _, route := range objectsOfKind(objs, "HTTPRoute") {
		for _, rule := range route.Spec.Rules {
			for _, f := range rule.Filters {
				if f.Type != "ExtensionRef" || f.ExtensionRef == nil {
					continue
				}
				ref := f.ExtensionRef
				if ref.Group != "traefik.io" || ref.Kind != "Middleware" {
					t.Errorf("HTTPRoute %s filter points at %s/%s %q: Traefik only resolves "+
						"traefik.io/Middleware, and anything else turns the rule into a 500",
						route.Metadata.Name, ref.Group, ref.Kind, ref.Name)
					continue
				}
				if !middlewares[ref.Name] {
					t.Errorf("HTTPRoute %s filter names Middleware %q, which deploy/ does not "+
						"define (have %v): the router is built against a middleware that "+
						"does not exist", route.Metadata.Name, ref.Name,
						slices.Sorted(maps.Keys(middlewares)))
				}
			}
		}
	}
}

func TestEveryMiddlewareUsesTheTraefikGroup(t *testing.T) {
	for _, mw := range objectsOfKind(deployObjects(t), "Middleware") {
		if mw.APIVersion != "traefik.io/v1alpha1" {
			t.Errorf("Middleware %s has apiVersion %q, want traefik.io/v1alpha1: the API server "+
				"rejects an unknown group, and the route that names it is left pointing at "+
				"nothing", mw.Metadata.Name, mw.APIVersion)
		}
	}
}

// The edge limits exist to separate one client from another. Traefik's rateLimit falls back to
// the remote address, but inFlightReq falls back to the Host header — every caller of the API
// sends the same one, so without an explicit ipStrategy they all share a single quota.
func TestEveryEdgeLimitIsPerClientIP(t *testing.T) {
	type limit struct {
		kind      string
		criterion *sourceCriterion
		// what Traefik does when sourceCriterion names nothing
		defaultIsIP bool
	}

	middlewares := objectsOfKind(deployObjects(t), "Middleware")

	var seen int
	for _, mw := range middlewares {
		var limits []limit
		if rl := mw.Spec.RateLimit; rl != nil {
			limits = append(limits, limit{"rateLimit", rl.SourceCriterion, true})
		}
		if ifr := mw.Spec.InFlightReq; ifr != nil {
			limits = append(limits, limit{"inFlightReq", ifr.SourceCriterion, false})
		}

		for _, l := range limits {
			seen++
			c := l.criterion
			switch {
			case c != nil && c.RequestHost:
				t.Errorf("Middleware %s %s keys on requestHost: every client of this API sends "+
					"the same Host, so they all share one quota", mw.Metadata.Name, l.kind)
			case c != nil && c.RequestHeaderName != "":
				t.Errorf("Middleware %s %s keys on header %q: the client chooses its value, so "+
					"rotating it resets the limit", mw.Metadata.Name, l.kind, c.RequestHeaderName)
			case c != nil && c.IPStrategy != nil:
			case !l.defaultIsIP:
				t.Errorf("Middleware %s %s has no sourceCriterion.ipStrategy: Traefik then "+
					"groups by requestHost, and every client shares one quota. Set "+
					"`sourceCriterion: {ipStrategy: {}}`", mw.Metadata.Name, l.kind)
			}
		}
	}

	if seen == 0 {
		t.Fatal("no Middleware in deploy/ carries rateLimit or inFlightReq: per-IP limiting " +
			"belongs to the edge, and the app skips anonymous requests on purpose")
	}
}

func TestTraefikIsScheduledOnALabelledNode(t *testing.T) {
	var values traefikValues
	rootFile(t, "traefik-values.yaml", &values)
	var kind kindConfig
	rootFile(t, "kind.yaml", &kind)

	if len(values.NodeSelector) == 0 {
		return
	}

	for _, node := range kind.Nodes {
		matches := true
		for k, v := range values.NodeSelector {
			if node.Labels[k] != v {
				matches = false
				break
			}
		}
		if matches {
			return
		}
	}

	t.Errorf("traefik-values.yaml selects nodes with %v, but no node in kind.yaml carries those "+
		"labels: the Traefik pod stays Pending with FailedScheduling and cluster-up times out. "+
		"Set them under nodes[].labels — a kubeadmConfigPatches entry is matched by exact kind "+
		"name and is dropped silently when it does not match", values.NodeSelector)
}

func TestTraefiksHostPortIsMappedByKind(t *testing.T) {
	var values traefikValues
	rootFile(t, "traefik-values.yaml", &values)
	var kind kindConfig
	rootFile(t, "kind.yaml", &kind)

	hostPort := values.Ports.Web.HostPort
	if hostPort == nil {
		t.Fatal("traefik-values.yaml sets no ports.web.hostPort: kind has no load balancer, " +
			"so nothing on the host reaches Traefik")
	}

	var mapped []int
	for _, node := range kind.Nodes {
		for _, m := range node.ExtraPortMappings {
			mapped = append(mapped, m.ContainerPort)
		}
	}

	if !slices.Contains(mapped, *hostPort) {
		t.Errorf("Traefik binds hostPort %d, but kind.yaml maps only node ports %v to the host: "+
			"deploy-check never reaches the gateway", *hostPort, mapped)
	}
}

// Two pods cannot bind the same hostPort on one node. With the chart's default maxSurge of 1 the
// new pod waits for the old one's port and the old one waits for the new one to be Ready.
func TestATraefikUpgradeCanReleaseTheHostPort(t *testing.T) {
	var values traefikValues
	rootFile(t, "traefik-values.yaml", &values)

	if values.Ports.Web.HostPort == nil {
		return
	}

	surge := values.UpdateStrategy.RollingUpdate.MaxSurge
	if surge == nil || *surge != 0 {
		got := "unset (chart default 1)"
		if surge != nil {
			got = strconv.Itoa(*surge)
		}
		t.Errorf("updateStrategy.rollingUpdate.maxSurge = %s with hostPort set: every helm "+
			"upgrade deadlocks on a single node — didn't have free ports, then "+
			"ProgressDeadlineExceeded. Set maxSurge: 0 and maxUnavailable: 1", got)
	}
}
