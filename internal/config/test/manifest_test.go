package config_test

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	. "gin-boilerplate/internal/config"
)

type configMapFile struct {
	Data map[string]string `yaml:"data"`
}

type secretFile struct {
	StringData map[string]string `yaml:"stringData"`
}

type serviceFile struct {
	Spec struct {
		Ports []struct {
			Name string `yaml:"name"`
			Port int    `yaml:"port"`
		} `yaml:"ports"`
	} `yaml:"spec"`
}

type probeSpec struct {
	HTTPGet struct {
		Path string `yaml:"path"`
		Port string `yaml:"port"`
	} `yaml:"httpGet"`
}

type labelSelector struct {
	MatchLabels map[string]string `yaml:"matchLabels"`
}

type deploymentFile struct {
	Spec struct {
		Replicas int           `yaml:"replicas"`
		Selector labelSelector `yaml:"selector"`
		Template struct {
			Metadata struct {
				Labels map[string]string `yaml:"labels"`
			} `yaml:"metadata"`
			Spec struct {
				TerminationGracePeriodSeconds int `yaml:"terminationGracePeriodSeconds"`
				SecurityContext               struct {
					RunAsUser int `yaml:"runAsUser"`
				} `yaml:"securityContext"`
				InitContainers []struct {
					Name    string   `yaml:"name"`
					Image   string   `yaml:"image"`
					Command []string `yaml:"command"`
				} `yaml:"initContainers"`
				Containers []struct {
					Image string `yaml:"image"`
					Ports []struct {
						Name          string `yaml:"name"`
						ContainerPort int    `yaml:"containerPort"`
					} `yaml:"ports"`
					StartupProbe   probeSpec `yaml:"startupProbe"`
					ReadinessProbe probeSpec `yaml:"readinessProbe"`
					LivenessProbe  probeSpec `yaml:"livenessProbe"`
				} `yaml:"containers"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

// minAvailable and maxUnavailable are pointers: the API rejects both being set, and a plain int
// cannot tell "absent" from 0. A percentage ("50%") fails to unmarshal into *int and surfaces as a
// parse error naming the file, which is a fair trade for keeping this readable.
type pdbFile struct {
	Spec struct {
		MinAvailable   *int          `yaml:"minAvailable"`
		MaxUnavailable *int          `yaml:"maxUnavailable"`
		Selector       labelSelector `yaml:"selector"`
	} `yaml:"spec"`
}

type podMonitorFile struct {
	Spec struct {
		Selector            labelSelector `yaml:"selector"`
		PodMetricsEndpoints []struct {
			Port string `yaml:"port"`
			Path string `yaml:"path"`
		} `yaml:"podMetricsEndpoints"`
	} `yaml:"spec"`
}

func manifest(t *testing.T, name string, out any) {
	t.Helper()

	path := filepath.Join(moduleRoot(t), "deploy", name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read deploy/%s: %v", name, err)
	}
	if err := yaml.Unmarshal(raw, out); err != nil {
		t.Fatalf("parse deploy/%s: %v", name, err)
	}
}

func manifestConfigMap(t *testing.T) map[string]string {
	t.Helper()

	var cm configMapFile
	manifest(t, "configmap.example.yaml", &cm)

	return cm.Data
}

func podSpec(t *testing.T) deploymentFile {
	t.Helper()

	var dep deploymentFile
	manifest(t, "deployment.yaml", &dep)

	if n := len(dep.Spec.Template.Spec.Containers); n != 1 {
		t.Fatalf("containers = %d, want 1: these tests read the first one", n)
	}

	return dep
}

func TestEveryConfigKeyReachesTheCluster(t *testing.T) {
	var sec secretFile
	manifest(t, "secret.yaml.example", &sec)
	data := manifestConfigMap(t)

	declared := tagged(t, reflect.TypeFor[Config]())

	for _, key := range declared {
		_, inConfigMap := data[key]
		_, inSecret := sec.StringData[key]

		if !inConfigMap && !inSecret {
			t.Errorf("%s is read from the environment but is in neither deploy/configmap.example.yaml nor "+
				"deploy/secret.yaml.example: the pod never receives it and falls back to the "+
				"default, which points at localhost — a service that starts and quietly talks to "+
				"nothing", key)
		}
		if inConfigMap && inSecret {
			t.Errorf("%s is in both the ConfigMap and the Secret: envFrom applies the two in "+
				"order, so one silently wins, and neither file says which", key)
		}
	}

	for key := range data {
		if !slices.Contains(declared, key) {
			t.Errorf("configmap.example.yaml carries %s but no mapstructure tag reads it: either it was "+
				"renamed on one side only, or it stopped being a setting", key)
		}
	}
	for key := range sec.StringData {
		if !slices.Contains(declared, key) {
			t.Errorf("secret.yaml.example carries %s but no mapstructure tag reads it", key)
		}
	}
}

func TestGracePeriodOutlastsTheDrain(t *testing.T) {
	data := manifestConfigMap(t)

	drain, err := time.ParseDuration(data["SHUTDOWN_DRAIN_DELAY"])
	if err != nil {
		t.Fatalf("SHUTDOWN_DRAIN_DELAY = %q: %v", data["SHUTDOWN_DRAIN_DELAY"], err)
	}
	timeout, err := time.ParseDuration(data["SHUTDOWN_TIMEOUT"])
	if err != nil {
		t.Fatalf("SHUTDOWN_TIMEOUT = %q: %v", data["SHUTDOWN_TIMEOUT"], err)
	}

	budget := drain + timeout
	grace := time.Duration(podSpec(t).Spec.Template.Spec.TerminationGracePeriodSeconds) * time.Second

	if grace <= budget {
		t.Errorf("terminationGracePeriodSeconds = %v, but the shutdown budget is %v (%v drain + "+
			"%v timeout): kubelet sends SIGKILL before the drain finishes, so every rolling "+
			"update drops the requests still in flight — the exact failure the drain exists to "+
			"prevent", grace, budget, drain, timeout)
	}
}

func TestTheServiceNeverExposesTheAdminPort(t *testing.T) {
	data := manifestConfigMap(t)

	admin, err := strconv.Atoi(data["ADMIN_PORT"])
	if err != nil {
		t.Fatalf("ADMIN_PORT = %q: %v", data["ADMIN_PORT"], err)
	}
	app, err := strconv.Atoi(data["PORT"])
	if err != nil {
		t.Fatalf("PORT = %q: %v", data["PORT"], err)
	}

	var svc serviceFile
	manifest(t, "service.yaml", &svc)

	exposed := make([]int, 0, len(svc.Spec.Ports))
	for _, p := range svc.Spec.Ports {
		exposed = append(exposed, p.Port)
	}

	if slices.Contains(exposed, admin) {
		t.Errorf("the Service exposes ADMIN_PORT (%d): /debug/pprof/cmdline then hands the process "+
			"arguments to anything in the cluster, and goroutine?debug=2 hands over every stack "+
			"trace. The probes do not need it — kubelet reaches the pod IP directly", admin)
	}
	if !slices.Contains(exposed, app) {
		t.Errorf("the Service exposes %v, none of them PORT (%d): nothing can reach the API, and "+
			"DOWNSTREAMS_EXAMPLE_URL points at this Service, so the service cannot even call "+
			"itself", exposed, app)
	}
}

func TestEveryProbeTargetsTheAdminPort(t *testing.T) {
	data := manifestConfigMap(t)

	admin, err := strconv.Atoi(data["ADMIN_PORT"])
	if err != nil {
		t.Fatalf("ADMIN_PORT = %q: %v", data["ADMIN_PORT"], err)
	}

	container := podSpec(t).Spec.Template.Spec.Containers[0]

	adminName := ""
	for _, p := range container.Ports {
		if p.ContainerPort == admin {
			adminName = p.Name
		}
	}
	if adminName == "" {
		t.Fatalf("no containerPort matches ADMIN_PORT (%d): the probes have nothing to name", admin)
	}

	probes := map[string]probeSpec{
		"startupProbe":   container.StartupProbe,
		"readinessProbe": container.ReadinessProbe,
		"livenessProbe":  container.LivenessProbe,
	}
	for name, p := range probes {
		if p.HTTPGet.Port != adminName {
			t.Errorf("%s targets port %q, want %q: /health/* is registered on the admin engine "+
				"only, so a probe pointed at the API port fails forever and the pod is killed on "+
				"a loop", name, p.HTTPGet.Port, adminName)
		}
	}

	if got := probes["livenessProbe"].HTTPGet.Path; got != "/health/live" {
		t.Errorf("livenessProbe path = %q, want /health/live: readiness checks the dependencies, "+
			"so using it for liveness restarts the pod whenever Postgres blinks", got)
	}
}

func TestTheMigrationInitContainerRunsTheSameImage(t *testing.T) {
	spec := podSpec(t).Spec.Template.Spec

	if len(spec.InitContainers) == 0 {
		t.Fatal("no initContainers: nothing applies the migrations, so a copied service deploys " +
			"onto whatever schema happens to already be there")
	}

	app := spec.Containers[0].Image
	for _, init := range spec.InitContainers {
		if init.Image != app {
			t.Errorf("initContainer %q runs %s while the server runs %s: the schema and the code "+
				"that reads it come from two different builds, and nothing fails loudly — the pod "+
				"goes Ready and only some queries break", init.Name, init.Image, app)
		}
	}
}

func TestTheMigrationInitContainerDoesNotStartTheServer(t *testing.T) {
	for _, init := range podSpec(t).Spec.Template.Spec.InitContainers {
		if len(init.Command) < 2 || init.Command[len(init.Command)-1] != "migrate" {
			t.Errorf("initContainer %q runs %v: without the migrate subcommand the binary starts "+
				"the HTTP server instead, the init container never exits, and the pod hangs in "+
				"Init forever without ever reporting an error", init.Name, init.Command)
		}
	}
}

func disruptionBudget(t *testing.T) pdbFile {
	t.Helper()

	var pdb pdbFile
	manifest(t, "pdb.yaml", &pdb)

	return pdb
}

func TestThePDBSelectsTheDeploymentsPods(t *testing.T) {
	want := podSpec(t).Spec.Selector.MatchLabels
	got := disruptionBudget(t).Spec.Selector.MatchLabels

	if len(want) == 0 {
		t.Fatal("deployment.yaml has no spec.selector.matchLabels: nothing to compare against")
	}
	if !maps.Equal(got, want) {
		t.Errorf("pdb.yaml selects %v, the Deployment selects %v: a PDB that matches no pod is not "+
			"an error to Kubernetes — it is admitted, `kubectl get pdb` reports 0 expected pods, and "+
			"a node drain evicts every replica at once. The failure looks exactly like having no PDB "+
			"at all, which is why it survives a review", got, want)
	}
}

func podMonitor(t *testing.T) podMonitorFile {
	t.Helper()

	var pm podMonitorFile
	manifest(t, "podmonitor.yaml", &pm)

	return pm
}

// kubeconform validates the shape of podmonitor.yaml, never its correspondence to anything else:
// measured 2026-08-17, a typo in the selector and a typo in the port name both pass -strict,
// because every string is schema-valid. Both sides of each pair live in this repository, so the
// two tests below cover exactly what the schema structurally cannot see.
func TestThePodMonitorSelectsTheDeploymentsPods(t *testing.T) {
	labels := podSpec(t).Spec.Template.Metadata.Labels
	selector := podMonitor(t).Spec.Selector.MatchLabels

	if len(labels) == 0 {
		t.Fatal("deployment.yaml has no spec.template.metadata.labels: nothing to compare against")
	}
	if len(selector) == 0 {
		t.Fatal("podmonitor.yaml has an empty selector: it matches every pod in the namespace, so " +
			"Prometheus scrapes whatever else is deployed beside this service")
	}

	for k, want := range selector {
		got, ok := labels[k]
		if !ok || got != want {
			t.Errorf("podmonitor.yaml selects %s=%q, the pods carry %v: a PodMonitor that matches "+
				"no pod is not an error to Kubernetes — it is admitted, Prometheus simply finds "+
				"zero targets, and the only symptom is metrics that never arrive", k, want, labels)
		}
	}
}

func TestThePodMonitorScrapesTheAdminPortByName(t *testing.T) {
	data := manifestConfigMap(t)

	admin, err := strconv.Atoi(data["ADMIN_PORT"])
	if err != nil {
		t.Fatalf("ADMIN_PORT = %q: %v", data["ADMIN_PORT"], err)
	}

	declared := make(map[string]int)
	for _, c := range podSpec(t).Spec.Template.Spec.Containers {
		for _, p := range c.Ports {
			declared[p.Name] = p.ContainerPort
		}
	}

	endpoints := podMonitor(t).Spec.PodMetricsEndpoints
	if len(endpoints) == 0 {
		t.Fatal("podmonitor.yaml declares no podMetricsEndpoints: nothing is scraped")
	}

	for _, e := range endpoints {
		port, ok := declared[e.Port]
		if !ok {
			t.Errorf("podmonitor.yaml scrapes port %q, the pod declares %v: the name has to match a "+
				"containerPort name, and a name that matches nothing yields a target that never "+
				"appears rather than an error", e.Port, declared)

			continue
		}
		if port != admin {
			t.Errorf("podmonitor.yaml scrapes %q (%d), but ADMIN_PORT is %d: /metrics is served by "+
				"the admin engine only, so scraping the API port collects a 404 instead",
				e.Port, port, admin)
		}
		if e.Path != "" && e.Path != "/metrics" {
			t.Errorf("podmonitor.yaml scrapes path %q: the admin engine mounts the registry at "+
				"/metrics, and any other path answers 404 while the target still reports as "+
				"configured", e.Path)
		}
	}
}

func TestThePDBAllowsADrainToFinishAndStillKeepsAPodUp(t *testing.T) {
	spec := disruptionBudget(t).Spec
	replicas := podSpec(t).Spec.Replicas

	switch {
	case spec.MinAvailable != nil && spec.MaxUnavailable != nil:
		t.Fatal("pdb.yaml sets both minAvailable and maxUnavailable: the API server rejects the " +
			"object, so the first apply of this file fails")
	case spec.MinAvailable == nil && spec.MaxUnavailable == nil:
		t.Fatal("pdb.yaml sets neither minAvailable nor maxUnavailable: the object budgets nothing")
	}

	if spec.MaxUnavailable != nil {
		if *spec.MaxUnavailable < 1 {
			t.Errorf("maxUnavailable = %d: no voluntary eviction is ever permitted, so "+
				"`kubectl drain` on either node blocks forever instead of failing — routine "+
				"maintenance hangs and the cause is one line in this file",
				*spec.MaxUnavailable)
		}
		if *spec.MaxUnavailable >= replicas {
			t.Errorf("maxUnavailable = %d with replicas = %d: the budget permits every pod to go "+
				"at once, which is the outage the PDB exists to prevent",
				*spec.MaxUnavailable, replicas)
		}

		return
	}

	if *spec.MinAvailable < 1 {
		t.Errorf("minAvailable = %d: the budget permits every pod to be evicted at once, which is "+
			"the outage the PDB exists to prevent", *spec.MinAvailable)
	}
	if *spec.MinAvailable >= replicas {
		t.Errorf("minAvailable = %d with replicas = %d: the budget can never be satisfied by "+
			"evicting anything, so `kubectl drain` blocks forever rather than failing. Raising "+
			"replicas without raising this is fine; raising this to meet replicas is the trap",
			*spec.MinAvailable, replicas)
	}
}

var configMapNullValue = regexp.MustCompile(`(?m)^\s{2,}([A-Z0-9_]+):[ \t]*(#.*)?$`)

func TestNoConfigMapValueIsNull(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "deploy", "configmap.example.yaml"))
	if err != nil {
		t.Fatalf("read deploy/configmap.example.yaml: %v", err)
	}

	for _, m := range configMapNullValue.FindAllSubmatch(raw, -1) {
		t.Errorf("configmap.example.yaml: %s has no value. The cluster stores that as \"\", so the file says "+
			"one thing (nothing was decided yet) and the ConfigMap holds another — and viper reads an "+
			"empty variable as unset, so the code's default applies. On a key whose default points at "+
			"localhost, that is a service that starts, goes Ready, and quietly talks to nothing. "+
			"Write \"\" where the empty value is the decision, and delete the key where it is not", m[1])
	}
}

var dockerfileUID = regexp.MustCompile(`adduser[^\n]*?-u\s+(\d+)`)

func TestRunAsUserMatchesTheDockerfile(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}

	m := dockerfileUID.FindSubmatch(raw)
	if m == nil {
		t.Fatal("no `adduser -u <uid>` in the Dockerfile: the image no longer creates the user " +
			"the Deployment insists on running as")
	}
	want, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatalf("uid %q in the Dockerfile: %v", m[1], err)
	}

	got := podSpec(t).Spec.Template.Spec.SecurityContext.RunAsUser
	if got != want {
		t.Errorf("runAsUser = %d, Dockerfile creates uid %d: the container starts as a uid that "+
			"owns nothing in its own image", got, want)
	}
}
