package config_test

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	. "gin-boilerplate/internal/config"
)

// The ConfigMap and Secret the kind cluster runs with. Unlike deploy/configmap.yaml and
// deploy/secret.yaml they are tracked, because CI applies them to a cluster it builds from
// nothing — every mistake below would otherwise surface minutes into a cluster build, as a
// rollout that never finishes.
func localConfig(t *testing.T) (data, secret map[string]string) {
	t.Helper()

	var cm configMapFile
	manifest(t, "local/configmap.yaml", &cm)

	var sec secretFile
	manifest(t, "local/secret.yaml", &sec)

	return cm.Data, sec.StringData
}

type keyRef struct {
	Name string `yaml:"name"`
	Key  string `yaml:"key"`
}

type localObject struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name string `yaml:"name"`
	} `yaml:"metadata"`
	Spec struct {
		Template struct {
			Spec struct {
				Containers []struct {
					Name string `yaml:"name"`
					Env  []struct {
						Name      string `yaml:"name"`
						ValueFrom struct {
							ConfigMapKeyRef *keyRef `yaml:"configMapKeyRef"`
							SecretKeyRef    *keyRef `yaml:"secretKeyRef"`
						} `yaml:"valueFrom"`
					} `yaml:"env"`
				} `yaml:"containers"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

// localObjects decodes every document in every file under deploy/local. manifest() reads only the
// first document of a file, and each dependency file carries its Service before its Deployment.
func localObjects(t *testing.T) []localObject {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(moduleRoot(t), "deploy", "local", "*.yaml"))
	if err != nil {
		t.Fatalf("glob deploy/local: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("deploy/local holds no manifests")
	}

	var out []localObject
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}

		dec := yaml.NewDecoder(bytes.NewReader(raw))
		for {
			var obj localObject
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

// The pod receives the local ConfigMap and Secret through envFrom, so setting exactly those values
// as environment variables and calling Load reproduces what the server sees at boot. A rule the
// local values break — a ratio without an endpoint, a group field left behind while its flag is
// off — fails here in milliseconds instead of as a CrashLoopBackOff in CI.
func TestTheLocalConfigLoads(t *testing.T) {
	data, secret := localConfig(t)

	clearConfigEnv(t)
	for key, value := range data {
		t.Setenv(key, value)
	}
	for key, value := range secret {
		t.Setenv(key, value)
	}

	if _, err := Load(version); err != nil {
		t.Fatalf("Load with deploy/local/configmap.yaml and deploy/local/secret.yaml = %v\n"+
			"the pod exits before it listens, so the rollout in CI times out instead of failing "+
			"with this message", err)
	}
}

func TestTheLocalConfigNamesOnlySettings(t *testing.T) {
	data, secret := localConfig(t)
	declared := tagged(t, reflect.TypeFor[Config]())

	for key := range data {
		if !slices.Contains(declared, key) {
			t.Errorf("deploy/local/configmap.yaml carries %s but no mapstructure tag reads it: a "+
				"misspelled key is not an error to anyone — the server reads its default instead, "+
				"and for a host that default is localhost", key)
		}
		if _, ok := secret[key]; ok {
			t.Errorf("%s is in both the local ConfigMap and the local Secret: envFrom applies the "+
				"two in order, so one silently wins", key)
		}
	}
	for key := range secret {
		if !slices.Contains(declared, key) {
			t.Errorf("deploy/local/secret.yaml carries %s but no mapstructure tag reads it", key)
		}
	}
}

// Every address the local config dials has to be the name of a Service in deploy/local. An IP
// copied from a Docker network is the failure this pins: the address belongs to a bridge the kind
// node is not attached to, and Docker reassigns it on restart — 172.25.0.4 was Postgres once and
// jaeger by the time the migration tried to reach it, which surfaced as a 133-second dial timeout
// per attempt rather than as an error naming the cause.
func TestEveryLocalAddressIsALocalService(t *testing.T) {
	data, _ := localConfig(t)

	services := map[string]bool{}
	for _, obj := range localObjects(t) {
		if obj.Kind == "Service" {
			services[obj.Metadata.Name] = true
		}
	}

	for key, value := range data {
		if value == "" {
			continue
		}

		var host string
		switch {
		case strings.HasSuffix(key, "_HOST"):
			host = value
		case strings.HasSuffix(key, "_ENDPOINT") && strings.Contains(value, "://"):
			u, err := url.Parse(value)
			if err != nil {
				t.Errorf("%s = %q does not parse as a URL: %v", key, value, err)

				continue
			}
			host = u.Hostname()
		case strings.HasSuffix(key, "_ENDPOINT"):
			h, _, err := net.SplitHostPort(value)
			if err != nil {
				t.Errorf("%s = %q is not host:port: %v", key, value, err)

				continue
			}
			host = h
		default:
			continue
		}

		if !services[host] {
			t.Errorf("%s points at %q, which is not a Service in deploy/local (have %v): the "+
				"cluster resolves only its own Service names, and an IP from a Docker network is "+
				"neither routable from the kind node nor stable across restarts",
				key, host, slices.Sorted(maps.Keys(services)))
		}
	}
}

// A dependency pod reads its credentials from the application's ConfigMap and Secret, so that
// there is one place to change them. Which of the two a key lives in is settled by the .example
// files; a reference to the wrong one passes kubeconform, since configMapKeyRef and secretKeyRef
// are both valid, and then leaves the pod in CreateContainerConfigError. Worse, if a key of the
// same name ever appeared in the ConfigMap, a password would travel through an object that
// `kubectl get cm -o yaml` prints in the clear.
func TestLocalDependenciesReadEachKeyFromWhereItLives(t *testing.T) {
	var cmExample configMapFile
	manifest(t, "configmap.yaml.example", &cmExample)
	var secExample secretFile
	manifest(t, "secret.yaml.example", &secExample)

	var cmName, secName string
	for _, obj := range localObjects(t) {
		switch obj.Kind {
		case "ConfigMap":
			cmName = obj.Metadata.Name
		case "Secret":
			secName = obj.Metadata.Name
		}
	}
	if cmName == "" || secName == "" {
		t.Fatalf("deploy/local carries ConfigMap %q and Secret %q: every dependency reads its "+
			"credentials from the pair, so without them each pod waits in "+
			"CreateContainerConfigError", cmName, secName)
	}

	for _, obj := range localObjects(t) {
		if obj.Kind != "Deployment" {
			continue
		}
		for _, c := range obj.Spec.Template.Spec.Containers {
			for _, env := range c.Env {
				where := obj.Metadata.Name + "/" + c.Name + " " + env.Name

				if ref := env.ValueFrom.ConfigMapKeyRef; ref != nil {
					if _, ok := secExample.StringData[ref.Key]; ok {
						t.Errorf("%s reads %s through configMapKeyRef, but %s is a Secret key: the "+
							"pod waits in CreateContainerConfigError for a key the ConfigMap never "+
							"carries", where, ref.Key, ref.Key)
					} else if _, ok := cmExample.Data[ref.Key]; !ok {
						t.Errorf("%s reads %s, which no ConfigMap declares", where, ref.Key)
					}
					if ref.Name != cmName {
						t.Errorf("%s names ConfigMap %q, the local one is %q", where, ref.Name, cmName)
					}
				}

				if ref := env.ValueFrom.SecretKeyRef; ref != nil {
					if _, ok := cmExample.Data[ref.Key]; ok {
						t.Errorf("%s reads %s through secretKeyRef, but %s is a ConfigMap key",
							where, ref.Key, ref.Key)
					} else if _, ok := secExample.StringData[ref.Key]; !ok {
						t.Errorf("%s reads %s, which no Secret declares", where, ref.Key)
					}
					if ref.Name != secName {
						t.Errorf("%s names Secret %q, the local one is %q", where, ref.Name, secName)
					}
				}
			}
		}
	}
}
