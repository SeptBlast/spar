package security

import (
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Placeholders in suggested fixes that the user has to replace.
const (
	placeholderVersion   = "REPLACE_WITH_VERSION"
	placeholderResources = "REPLACE_WITH_RESOURCES"
	placeholderAPIGroup  = "REPLACE_WITH_API_GROUP"
	placeholderURL       = "REPLACE_WITH_URL"
	// Not a valid port name, so the API server refuses it too.
	placeholderPort = "REPLACE_WITH_PORT"
)

// Placeholders are the values a suggested fix leaves for the user; saving one
// unedited would break the object.
var Placeholders = []string{placeholderVersion, placeholderResources, placeholderAPIGroup, placeholderURL, placeholderPort}

// Defaults of suggested fixes.
const (
	fixUserID      int64 = 10001
	fixCPULimit          = "500m"
	fixMemoryLimit       = "256Mi"
	secretMountDir       = "/var/run/secrets/app/" //nolint:gosec // a path, not a credential
)

// podCheck is a check of a pod spec.
type podCheck struct {
	CheckInfo
	// detect names what fails, or returns "" when the spec passes.
	detect func(*corev1.PodSpec) string
	// fix changes spec, the unstructured form of typed, in place.
	fix func(spec map[string]any, typed *corev1.PodSpec)
}

func typedSpec(m map[string]any, kind string) (*corev1.PodSpec, bool) {
	var p corev1.PodSpec
	if podSpecPath(kind) == nil || !fromMap(m, &p) {
		return nil, false
	}
	return &p, true
}

// ephemeral are the debug containers of a pod, as containers.
func ephemeral(p *corev1.PodSpec) []corev1.Container {
	out := make([]corev1.Container, len(p.EphemeralContainers))
	for i := range p.EphemeralContainers {
		out[i] = corev1.Container(p.EphemeralContainers[i].EphemeralContainerCommon)
	}
	return out
}

// allContainers are the init, regular and ephemeral containers.
func allContainers(p *corev1.PodSpec) []corev1.Container {
	return slices.Concat(p.InitContainers, p.Containers, ephemeral(p))
}

// failing names the containers bad reports.
func failing(cs []corev1.Container, bad func(*corev1.Container) bool) string {
	var names []string
	for i := range cs {
		if bad(&cs[i]) {
			names = append(names, cs[i].Name)
		}
	}
	return list(names)
}

// eachContainer calls fn with the unstructured map of every container whose
// typed form bad reports.
func eachContainer(spec map[string]any, typed *corev1.PodSpec, bad func(*corev1.Container) bool, fn func(map[string]any, *corev1.Container)) {
	for field, cs := range map[string][]corev1.Container{
		"initContainers": typed.InitContainers, "containers": typed.Containers, "ephemeralContainers": ephemeral(typed),
	} {
		raw, _ := spec[field].([]any)
		for i := range cs {
			if i >= len(raw) || !bad(&cs[i]) {
				continue
			}
			if m, ok := raw[i].(map[string]any); ok {
				fn(m, &cs[i])
			}
		}
	}
}

// child is the map at m[key], created when absent.
func child(m map[string]any, key string) map[string]any {
	c, ok := m[key].(map[string]any)
	if !ok {
		c = map[string]any{}
		m[key] = c
	}
	return c
}

func appendItem(m map[string]any, key string, item any) {
	l, _ := m[key].([]any)
	m[key] = append(l, item)
}

func privileged(c *corev1.Container) bool {
	return c.SecurityContext != nil && c.SecurityContext.Privileged != nil && *c.SecurityContext.Privileged
}

func windows(p *corev1.PodSpec) bool {
	return p.OS != nil && p.OS.Name == corev1.Windows || p.NodeSelector[corev1.LabelOSStable] == string(corev1.Windows)
}

// runAsUser and runAsNonRoot are the effective settings of c in p.
func runAsUser(p *corev1.PodSpec, c *corev1.Container) *int64 {
	if c.SecurityContext != nil && c.SecurityContext.RunAsUser != nil {
		return c.SecurityContext.RunAsUser
	}
	if p.SecurityContext != nil {
		return p.SecurityContext.RunAsUser
	}
	return nil
}

func runAsNonRoot(p *corev1.PodSpec, c *corev1.Container) bool {
	if c.SecurityContext != nil && c.SecurityContext.RunAsNonRoot != nil {
		return *c.SecurityContext.RunAsNonRoot
	}
	return p.SecurityContext != nil && p.SecurityContext.RunAsNonRoot != nil && *p.SecurityContext.RunAsNonRoot
}

func mayRunAsRoot(p *corev1.PodSpec) func(*corev1.Container) bool {
	return func(c *corev1.Container) bool {
		if windows(p) {
			return false
		}
		if uid := runAsUser(p, c); uid != nil {
			return *uid == 0
		}
		return !runAsNonRoot(p, c)
	}
}

func mayEscalate(p *corev1.PodSpec) func(*corev1.Container) bool {
	return func(c *corev1.Container) bool {
		sc := c.SecurityContext
		return !windows(p) && (sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation)
	}
}

func hostPaths(p *corev1.PodSpec) string {
	var out []string
	for i := range p.Volumes {
		if h := p.Volumes[i].HostPath; h != nil {
			out = append(out, h.Path)
		}
	}
	return list(out)
}

// limited reports a limit on name for c, its own or the pod's.
func limited(p *corev1.PodSpec, c *corev1.Container, name corev1.ResourceName) bool {
	if _, ok := c.Resources.Limits[name]; ok {
		return true
	}
	if p.Resources == nil {
		return false
	}
	_, ok := p.Resources.Limits[name]
	return ok
}

func missingLimits(p *corev1.PodSpec) func(*corev1.Container) bool {
	return func(c *corev1.Container) bool {
		return !limited(p, c, corev1.ResourceCPU) || !limited(p, c, corev1.ResourceMemory)
	}
}

// untagged splits image into its repository and whether it follows a moving
// tag: none, or latest, without a digest.
func untagged(image string) (repo string, moving bool) {
	if strings.Contains(image, "@") {
		return image, false
	}
	// A colon before the last slash is a registry port.
	slash := strings.LastIndexByte(image, '/')
	colon := strings.LastIndexByte(image, ':')
	if colon <= slash {
		return image, true
	}
	return image[:colon], image[colon+1:] == "latest"
}

func movingImage(c *corev1.Container) bool {
	_, moving := untagged(c.Image)
	return moving
}

func missingProbe(c *corev1.Container) bool { return c.LivenessProbe == nil || c.ReadinessProbe == nil }

func tcpPort(p corev1.ContainerPort) bool {
	return p.Protocol == "" || p.Protocol == corev1.ProtocolTCP
}

// longRunning is false for Job-like pods, which need no probes.
func longRunning(p *corev1.PodSpec) bool {
	return p.RestartPolicy == "" || p.RestartPolicy == corev1.RestartPolicyAlways
}

// secretNames are the Secrets c reads into its environment. Only names: the
// values are never read.
func secretNames(c *corev1.Container) []string {
	var out []string
	for _, e := range c.Env {
		if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
			out = append(out, e.ValueFrom.SecretKeyRef.Name)
		}
	}
	for _, e := range c.EnvFrom {
		if e.SecretRef != nil {
			out = append(out, e.SecretRef.Name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func secretEnv(c *corev1.Container) bool { return len(secretNames(c)) > 0 }

// volumeName is a volume name for a Secret that taken does not hold: Secret
// names may be longer than a volume name and may hold dots.
func volumeName(secret string, taken map[string]bool) string {
	base := "secret-" + strings.ReplaceAll(secret, ".", "-")
	name := base
	for n := 2; ; n++ {
		suffix := strings.TrimPrefix(name, base)
		if len(base)+len(suffix) > validation.DNS1123LabelMaxLength {
			name = strings.TrimRight(base[:validation.DNS1123LabelMaxLength-len(suffix)], "-") + suffix
		}
		if !taken[name] {
			return name
		}
		name = base + "-" + strconv.Itoa(n)
	}
}

// requiredSecrets are the Secrets some reference does not mark optional: a
// missing one already stops the pod from starting.
func requiredSecrets(cs []corev1.Container) map[string]bool {
	out := map[string]bool{}
	mark := func(name string, optional *bool) {
		if optional == nil || !*optional {
			out[name] = true
		}
	}
	for _, c := range cs {
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
				mark(e.ValueFrom.SecretKeyRef.Name, e.ValueFrom.SecretKeyRef.Optional)
			}
		}
		for _, e := range c.EnvFrom {
			if e.SecretRef != nil {
				mark(e.SecretRef.Name, e.SecretRef.Optional)
			}
		}
	}
	return out
}

// mountSecrets replaces a container's Secret environment with read-only files.
func mountSecrets(spec map[string]any, typed *corev1.PodSpec) {
	taken := map[string]bool{}
	for _, v := range typed.Volumes {
		taken[v.Name] = true
	}
	required := requiredSecrets(allContainers(typed))
	volumes := map[string]string{} // by Secret
	eachContainer(spec, typed, secretEnv, func(m map[string]any, c *corev1.Container) {
		keep := func(key string, secret func(map[string]any) bool) {
			l, _ := m[key].([]any)
			l = slices.DeleteFunc(slices.Clone(l), func(v any) bool {
				e, _ := v.(map[string]any)
				return secret(e)
			})
			if len(l) == 0 {
				delete(m, key)
				return
			}
			m[key] = l
		}
		keep("env", func(e map[string]any) bool {
			from, _ := e["valueFrom"].(map[string]any)
			return from["secretKeyRef"] != nil
		})
		keep("envFrom", func(e map[string]any) bool { return e["secretRef"] != nil })
		for _, name := range secretNames(c) {
			volume, ok := volumes[name]
			if !ok {
				volume = volumeName(name, taken)
				volumes[name], taken[volume] = volume, true
				source := map[string]any{"secretName": name}
				if !required[name] {
					source["optional"] = true
				}
				appendItem(spec, "volumes", map[string]any{"name": volume, "secret": source})
			}
			appendItem(m, "volumeMounts", map[string]any{"name": volume, "mountPath": secretMountDir + name, "readOnly": true})
		}
	})
}

// hostFlag is a check of one of the pod's host namespace settings.
func hostFlag(id, field, severity, why string, set func(*corev1.PodSpec) bool) podCheck {
	return podCheck{
		CheckInfo: CheckInfo{ID: id, Title: "Uses " + field, Severity: severity, Why: why,
			Remedy: "Removes " + field + ". Keep it only for node agents that cannot work without it."},
		detect: func(p *corev1.PodSpec) string {
			if set(p) {
				return field + ": true"
			}
			return ""
		},
		fix: func(spec map[string]any, _ *corev1.PodSpec) { delete(spec, field) },
	}
}

var podChecks = []podCheck{
	{
		CheckInfo: CheckInfo{ID: "privileged", Title: "Privileged container", Severity: Critical,
			Why:    "A privileged container has every capability and the node's devices: breaking out to the node is trivial.",
			Remedy: "Sets privileged to false. Add only the capabilities the program needs."},
		detect: func(p *corev1.PodSpec) string { return failing(allContainers(p), privileged) },
		fix: func(spec map[string]any, p *corev1.PodSpec) {
			eachContainer(spec, p, privileged, func(m map[string]any, _ *corev1.Container) {
				child(m, "securityContext")["privileged"] = false
			})
		},
	},
	{
		CheckInfo: CheckInfo{ID: "run-as-root", Title: "May run as root", Severity: Medium,
			Why:    "Without runAsNonRoot the image's user is used, often root: a compromised process starts with root in the container.",
			Remedy: "Requires a non-root user. The image must support one; set runAsUser to its user id."},
		detect: func(p *corev1.PodSpec) string { return failing(allContainers(p), mayRunAsRoot(p)) },
		fix: func(spec map[string]any, p *corev1.PodSpec) {
			eachContainer(spec, p, mayRunAsRoot(p), func(m map[string]any, c *corev1.Container) {
				sc := child(m, "securityContext")
				sc["runAsNonRoot"] = true
				if uid := runAsUser(p, c); uid != nil && *uid == 0 {
					sc["runAsUser"] = fixUserID
				}
			})
		},
	},
	{
		CheckInfo: CheckInfo{ID: "privilege-escalation", Title: "Privilege escalation allowed", Severity: Medium,
			Why:    "Unless allowPrivilegeEscalation is false, a process can gain more privileges than its parent through setuid programs.",
			Remedy: "Sets allowPrivilegeEscalation to false, and turns privileged off where set: a privileged container can always escalate."},
		detect: func(p *corev1.PodSpec) string { return failing(allContainers(p), mayEscalate(p)) },
		fix: func(spec map[string]any, p *corev1.PodSpec) {
			eachContainer(spec, p, mayEscalate(p), func(m map[string]any, _ *corev1.Container) {
				sc := child(m, "securityContext")
				sc["allowPrivilegeEscalation"] = false
				// The API server refuses false together with privileged.
				if sc["privileged"] == true {
					sc["privileged"] = false
				}
			})
		},
	},
	{
		CheckInfo: CheckInfo{ID: "host-path", Title: "Mounts a hostPath volume", Severity: High,
			Why:    "A hostPath volume exposes the node's files to the pod; writable paths can take over the node.",
			Remedy: "Replaces the volume with an emptyDir. Use a PersistentVolumeClaim if the data must survive."},
		detect: hostPaths,
		fix: func(spec map[string]any, p *corev1.PodSpec) {
			raw, _ := spec["volumes"].([]any)
			for i := range p.Volumes {
				if p.Volumes[i].HostPath != nil && i < len(raw) {
					raw[i] = map[string]any{"name": p.Volumes[i].Name, "emptyDir": map[string]any{}}
				}
			}
		},
	},
	hostFlag("host-network", "hostNetwork", High,
		"The pod shares the node's network: it can reach node-local services and sees other traffic.",
		func(p *corev1.PodSpec) bool { return p.HostNetwork }),
	hostFlag("host-pid", "hostPID", High,
		"The pod sees and can signal every process on the node.",
		func(p *corev1.PodSpec) bool { return p.HostPID }),
	hostFlag("host-ipc", "hostIPC", High,
		"The pod shares the node's shared memory and IPC objects with every host process.",
		func(p *corev1.PodSpec) bool { return p.HostIPC }),
	{
		CheckInfo: CheckInfo{ID: "missing-limits", Title: "Missing CPU or memory limit", Severity: Low,
			Why:    "A container without limits can starve its neighbours or get the node into memory pressure.",
			Remedy: "Adds the missing limits, from the requests where set. Size them from the container's real usage."},
		detect: func(p *corev1.PodSpec) string { return failing(p.Containers, missingLimits(p)) },
		fix: func(spec map[string]any, p *corev1.PodSpec) {
			eachContainer(spec, &corev1.PodSpec{Containers: p.Containers}, missingLimits(p), func(m map[string]any, c *corev1.Container) {
				limits := child(child(m, "resources"), "limits")
				for name, def := range map[corev1.ResourceName]string{corev1.ResourceCPU: fixCPULimit, corev1.ResourceMemory: fixMemoryLimit} {
					if limited(p, c, name) {
						continue
					}
					if req, ok := c.Resources.Requests[name]; ok {
						def = req.String()
					}
					limits[string(name)] = def
				}
			})
		},
	},
	{
		CheckInfo: CheckInfo{ID: "latest-tag", Title: "Image with latest or no tag", Severity: Low,
			Why:    "A moving tag means a restart can run different code, and rollbacks cannot return to what ran before.",
			Remedy: "Marks the tag to pin: replace " + placeholderVersion + " with the version or digest you run."},
		detect: func(p *corev1.PodSpec) string { return failing(allContainers(p), movingImage) },
		fix: func(spec map[string]any, p *corev1.PodSpec) {
			eachContainer(spec, p, movingImage, func(m map[string]any, c *corev1.Container) {
				repo, _ := untagged(c.Image)
				m["image"] = repo + ":" + placeholderVersion
			})
		},
	},
	{
		CheckInfo: CheckInfo{ID: "missing-probes", Title: "Missing liveness or readiness probe", Severity: Low,
			Why:    "Without probes a hung container keeps running and receives traffic before it is ready.",
			Remedy: "Adds TCP probes on the first TCP port, or a " + placeholderPort + " to fill in. Point them at a real health endpoint."},
		detect: func(p *corev1.PodSpec) string {
			if !longRunning(p) {
				return ""
			}
			return failing(p.Containers, missingProbe)
		},
		fix: func(spec map[string]any, p *corev1.PodSpec) {
			eachContainer(spec, &corev1.PodSpec{Containers: p.Containers}, missingProbe, func(m map[string]any, c *corev1.Container) {
				var port any = placeholderPort
				if i := slices.IndexFunc(c.Ports, tcpPort); i >= 0 {
					port = int64(c.Ports[i].ContainerPort)
				}
				for _, probe := range []string{"livenessProbe", "readinessProbe"} {
					if m[probe] == nil {
						m[probe] = map[string]any{"tcpSocket": map[string]any{"port": port}}
					}
				}
			})
		},
	},
	{
		CheckInfo: CheckInfo{ID: "secret-env", Title: "Secret exposed as environment variable", Severity: Medium,
			Why:    "Environment variables are inherited by child processes and often end up in crash dumps and logs.",
			Remedy: "Mounts the Secrets as read-only files under " + secretMountDir + ". The program must read them from there."},
		detect: func(p *corev1.PodSpec) string {
			var out []string
			for _, c := range allContainers(p) {
				if names := secretNames(&c); len(names) > 0 {
					out = append(out, c.Name+" (Secret "+list(names)+")")
				}
			}
			return list(out)
		},
		fix: mountSecrets,
	},
}
