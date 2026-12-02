package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/distribution/reference"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/psviderski/uncloud/api/pb"
)

const (
	ServiceModeReplicated = "replicated"
	ServiceModeGlobal     = "global"

	// UpdateOrderStartFirst starts the new container before stopping the old one.
	// This minimizes downtime but briefly runs both containers.
	UpdateOrderStartFirst = "start-first"
	// UpdateOrderStopFirst stops the old container before starting the new one.
	// This prevents data corruption for stateful services but causes brief downtime.
	UpdateOrderStopFirst = "stop-first"

	// PullPolicyAlways means the image is always pulled from the registry.
	PullPolicyAlways = "always"
	// PullPolicyMissing means the image is pulled from the registry only if it's not available on the machine where
	// a container is started. This is the default pull policy.
	// TODO: make each machine aware of the images on other machines and it possible to pull from them.
	// 	Pull from the registry only if the image is missing on all machines.
	PullPolicyMissing = "missing"
	// PullPolicyNever means the image is never pulled from the registry. A service with this pull policy can only be
	// deployed to machines where the image is already available.
	// TODO: see the TODO above for PullPolicyMissing. Pull from other machines in the cluster if available.
	PullPolicyNever = "never"
)

var (
	IDRegex       = regexp.MustCompile("^[0-9a-f]{32}$")
	DNSLabelRegex = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

func ValidateServiceID(id string) bool {
	return IDRegex.MatchString(id)
}

// ValidateServiceName checks that a service name is a lowercase DNS label and doesn't conflict with
// the machine DNS namespace or service IDs.
func ValidateServiceName(name string) error {
	if !DNSLabelRegex.MatchString(name) {
		return fmt.Errorf("invalid service name %q: must be 1-63 characters, lowercase letters, numbers, "+
			"and hyphens only, starting and ending with a letter or number", name)
	}
	if name == "m" {
		return fmt.Errorf("invalid service name %q: reserved for the machine DNS namespace", name)
	}
	if IDRegex.MatchString(name) {
		return fmt.Errorf(
			"invalid service name %q: must not match the service ID format (32 hexadecimal characters)", name)
	}

	return nil
}

// ServiceSpec defines the desired state of a service.
// ATTENTION: after changing this struct, verify if deploy.EvalContainerSpecChange needs to be updated.
type ServiceSpec struct {
	// Caddy is the optional Caddy reverse proxy configuration for the service.
	// Caddy and Ports cannot be specified simultaneously.
	Caddy *CaddySpec `json:",omitempty"`
	// Configs is a list of configuration objects that can be mounted into the container.
	Configs []ConfigSpec
	// Secrets is list of secret objects that can be mounted into the container.
	Secrets []SecretSpec
	// Container defines the desired state of each container in the service.
	Container ContainerSpec
	// Labels are key-value metadata attached to the service. Unlike container labels, they're not applied to Docker
	// containers. The "uncloud." key prefix is reserved for labels set by Uncloud.
	Labels map[string]string
	// Mode is the replication mode of the service. Default is ServiceModeReplicated if empty.
	Mode string
	Name string
	// Placement defines the placement constraints for the service.
	Placement Placement
	// Ports defines what service ports to publish to make the service accessible outside the cluster.
	// Caddy and Ports cannot be specified simultaneously.
	Ports []PortSpec
	// PreDeploy is an optional hook that runs a command in a temporary container before deploying the service.
	// The container uses the service's image and inherits its configuration.
	PreDeploy *PreDeployHook `json:",omitempty"`
	// Replicas is the number of containers to run for the service. Only valid for a replicated service.
	Replicas uint `json:",omitempty"`
	// UpdateConfig configures how the service is updated during a deployment.
	UpdateConfig UpdateConfig
	// Volumes is list of data volumes that can be mounted into the container.
	Volumes []VolumeSpec
}

// CaddyConfig returns the Caddy reverse proxy configuration for the service or an empty string if it's not defined.
func (s *ServiceSpec) CaddyConfig() string {
	if s.Caddy == nil {
		return ""
	}
	return strings.TrimSpace(s.Caddy.Config)
}

func (s *ServiceSpec) Volume(name string) (VolumeSpec, bool) {
	for _, v := range s.Volumes {
		if v.Name == name {
			return v, true
		}
	}
	return VolumeSpec{}, false
}

func (s *ServiceSpec) Config(name string) (ConfigSpec, bool) {
	for _, c := range s.Configs {
		if c.Name == name {
			return c, true
		}
	}
	return ConfigSpec{}, false
}

func (s *ServiceSpec) Secret(name string) (SecretSpec, bool) {
	for _, secret := range s.Secrets {
		if secret.Name == name {
			return secret, true
		}
	}
	return SecretSpec{}, false
}

// MountedDockerVolumes returns the list of volumes of VolumeTypeVolume type that are mounted into the container.
func (s *ServiceSpec) MountedDockerVolumes() []VolumeSpec {
	volumes := make(map[string]VolumeSpec)
	for _, m := range s.Container.VolumeMounts {
		if v, ok := s.Volume(m.VolumeName); ok && v.Type == VolumeTypeVolume {
			volumes[v.Name] = v
		}
	}

	return slices.Collect(maps.Values(volumes))
}

func (s *ServiceSpec) SetDefaults() ServiceSpec {
	spec := s.Clone()

	if spec.Mode == "" {
		spec.Mode = ServiceModeReplicated
	}
	// Ensure the replicated service has at least one replica.
	if spec.Mode == ServiceModeReplicated && spec.Replicas == 0 {
		spec.Replicas = 1
	}
	spec.Container = spec.Container.SetDefaults()

	for i, v := range spec.Volumes {
		spec.Volumes[i] = v.SetDefaults()
	}

	return spec
}

func (s *ServiceSpec) Validate() error {
	if err := s.Container.Validate(); err != nil {
		return err
	}
	// We want to allow reserved uncloud. labels in the service spec, because we can't distinguish between user-defined
	// in a Compose file and those set by a uc command.
	if err := ValidateLabelKeys(s.Labels); err != nil {
		return fmt.Errorf("invalid service labels: %w", err)
	}

	switch s.Mode {
	case "", ServiceModeGlobal, ServiceModeReplicated:
	default:
		return fmt.Errorf("invalid mode: %q", s.Mode)
	}

	if s.Name != "" {
		if err := ValidateServiceName(s.Name); err != nil {
			return err
		}
	}

	for _, p := range s.Ports {
		if (p.Mode == "" || p.Mode == PortModeIngress) &&
			p.Protocol != ProtocolHTTP && p.Protocol != ProtocolHTTPS {
			return fmt.Errorf("unsupported protocol for ingress port %d: %s", p.ContainerPort, p.Protocol)
		}
	}

	// TODO: validate there is no conflict between ports.

	// Validate that Caddy and Ports are not used together, unless all ports are host mode.
	if s.Caddy != nil && strings.TrimSpace(s.Caddy.Config) != "" && len(s.Ports) > 0 {
		// Check if all ports are in host mode.
		hasIngressPort := false
		for _, p := range s.Ports {
			if p.Mode == "" || p.Mode == PortModeIngress {
				hasIngressPort = true
				break
			}
		}
		if hasIngressPort {
			return fmt.Errorf("ingress ports and Caddy configuration cannot be specified simultaneously: " +
				"Caddy config is auto-generated from ingress ports, use only one of them. " +
				"Host mode ports can be used with Caddy config")
		}
	}

	// Validate volumes
	volumeNames := make(map[string]struct{})
	for _, v := range s.Volumes {
		if err := v.Validate(); err != nil {
			return fmt.Errorf("invalid volume: %w", err)
		}
		if _, ok := volumeNames[v.Name]; ok {
			return fmt.Errorf("duplicate volume name: '%s'", v.Name)
		}
		volumeNames[v.Name] = struct{}{}
	}

	for _, m := range s.Container.VolumeMounts {
		if !slices.ContainsFunc(s.Volumes, func(v VolumeSpec) bool {
			return v.Name == m.VolumeName
		}) {
			return fmt.Errorf("volume mount references a volume that doesn't exist in the service spec: '%s'",
				m.VolumeName)
		}
	}

	// Validate configs
	if err := ValidateConfigsAndMounts(s.Configs, s.Container.ConfigMounts); err != nil {
		return fmt.Errorf("validate service configs and mounts: %w", err)
	}

	// Validate secrets
	if err := ValidateSecretsAndMounts(s.Secrets, s.Container.SecretMounts); err != nil {
		return fmt.Errorf("validate service secrets and mounts: %w", err)
	}

	if s.PreDeploy != nil {
		if err := s.PreDeploy.Validate(); err != nil {
			return err
		}
	}

	if err := validateRuntimeTemplates(s); err != nil {
		return fmt.Errorf("validate runtime templates: %w", err)
	}

	return nil
}

func (s *ServiceSpec) Clone() ServiceSpec {
	spec := *s

	if s.Caddy != nil {
		caddyCopy := *s.Caddy
		spec.Caddy = &caddyCopy
	}
	spec.Container = s.Container.Clone()
	spec.Labels = maps.Clone(s.Labels)
	spec.PreDeploy = s.PreDeploy.Clone()

	if s.Ports != nil {
		spec.Ports = make([]PortSpec, len(s.Ports))
		copy(spec.Ports, s.Ports)
	}

	if s.Volumes != nil {
		spec.Volumes = make([]VolumeSpec, len(s.Volumes))
		for i, v := range s.Volumes {
			spec.Volumes[i] = v.Clone()
		}
	}

	return spec
}

// ContainerSpec defines the desired state of a container in a service.
// ATTENTION: after changing this struct, verify if deploy.EvalContainerSpecChange needs to be updated.
type ContainerSpec struct {
	// Specifies which additional capabilities should be added for the container.
	CapAdd []string
	// Specifies which capabilities should be dropped from the container.
	CapDrop []string
	// Command overrides the default CMD of the image to be executed when running a container.
	Command []string
	// Entrypoint overrides the default ENTRYPOINT of the image.
	Entrypoint []string
	// Env defines the environment variables to set inside the container.
	Env EnvVars
	// Healthcheck defines the health check configuration for the container or overrides the health check options
	// defined in the image. If nil, the image's default health check is used.
	Healthcheck *HealthcheckSpec `json:",omitempty"`
	Image       string
	// Run a custom init inside the container. If nil, use the daemon's configured settings.
	Init *bool
	// Labels are user-defined key-value metadata applied as Docker labels to each container in the service.
	// Docker labels are immutable so changing them requires recreating the containers.
	// Keys must not use the reserved "uncloud." prefix.
	Labels map[string]string
	// LogDriver overrides the default logging driver for the container. Each Docker daemon can have its own default.
	LogDriver *LogDriver
	// PidMode sets the PID namespace mode for the container. Currently only "" or "host" is supported.
	PidMode string
	// Tty allocates a pseudo-TTY and connects the container's standard streams to it.
	// Standard output and standard error share one stream.
	Tty bool
	// OpenStdin allocates standard input and keeps it open.
	OpenStdin bool
	// Privileged gives extended privileges to the container. This is a security risk and should be used with caution.
	Privileged bool
	// PullPolicy determines when to pull the image from the registry or use the image already available in the cluster.
	// Default is PullPolicyMissing if empty.
	PullPolicy string
	// Resource allocation for the container.
	Resources ContainerResources
	// Runtime is the OCI runtime used to run the container, such as runc or nvidia.
	// The runtime must be installed on the machine. Empty means the Docker daemon default.
	Runtime string `json:",omitempty"`
	// StopGracePeriod is how long to wait after SIGTERM before sending SIGKILL when stopping the container.
	// Default is 10 seconds if not specified.
	StopGracePeriod *time.Duration `json:",omitempty"`
	// Namespaced kernel parameters to be set in the container.
	Sysctls map[string]string
	// User overrides the default user of the image used to run the container. Format: user|UID[:group|GID].
	User string
	// VolumeMounts specifies how volumes are mounted into the container filesystem.
	// Each mount references a volume defined in ServiceSpec.Volumes.
	VolumeMounts []VolumeMount
	// ConfigMounts specifies how configs are mounted into the container filesystem.
	// Each mount references a config defined in ServiceSpec.Configs.
	ConfigMounts []ConfigMount
	// SecretMounts specifies how secrets are mounted into the container filesystem.
	// Each mount references a secret defined in ServiceSpec.Secrets.
	SecretMounts []SecretMount
	// Volumes is list of data volumes to mount into the container.
	// TODO(lhf): delete all usage, has been replaced with []VolumeMounts.
	Volumes []string
}

// SetDefaults returns a copy of the container spec with default values set.
func (s *ContainerSpec) SetDefaults() ContainerSpec {
	spec := s.Clone()
	if spec.LogDriver == nil {
		spec.LogDriver = &LogDriver{
			Name:    "local",
			Options: map[string]string{},
		}
	}
	if spec.PullPolicy == "" {
		spec.PullPolicy = PullPolicyMissing
	}

	return spec
}

func (s *ContainerSpec) Validate() error {
	if _, err := reference.ParseDockerRef(s.Image); err != nil {
		return fmt.Errorf("invalid image '%s': %w", s.Image, err)
	}
	if err := ValidateLabels(s.Labels); err != nil {
		return fmt.Errorf("invalid container labels: %w", err)
	}

	for _, m := range s.VolumeMounts {
		if err := m.Validate(); err != nil {
			return fmt.Errorf("invalid volume mount: %w", err)
		}
	}

	return nil
}

func (s *ContainerSpec) Equals(spec ContainerSpec) bool {
	orig := s.SetDefaults()
	spec = spec.SetDefaults()

	// Volumes
	slices.Sort(orig.Volumes)
	slices.Sort(spec.Volumes)

	// Volume mounts
	sortVolumeMounts(orig.VolumeMounts)
	sortVolumeMounts(spec.VolumeMounts)

	// Config mounts
	sortConfigMounts(orig.ConfigMounts)
	sortConfigMounts(spec.ConfigMounts)

	// Secrets
	sortSecretMounts(orig.SecretMounts)
	sortSecretMounts(spec.SecretMounts)

	return cmp.Equal(orig, spec, cmpopts.EquateEmpty())
}

func (s *ContainerSpec) Clone() ContainerSpec {
	spec := *s

	if s.CapAdd != nil {
		spec.CapAdd = make([]string, len(s.CapAdd))
		copy(spec.CapAdd, s.CapAdd)
	}
	if s.CapDrop != nil {
		spec.CapDrop = make([]string, len(s.CapDrop))
		copy(spec.CapDrop, s.CapDrop)
	}
	if s.Command != nil {
		spec.Command = make([]string, len(s.Command))
		copy(spec.Command, s.Command)
	}
	if s.Entrypoint != nil {
		spec.Entrypoint = make([]string, len(s.Entrypoint))
		copy(spec.Entrypoint, s.Entrypoint)
	}
	if s.Env != nil {
		spec.Env = make(EnvVars, len(s.Env))
		maps.Copy(spec.Env, s.Env)
	}
	if s.Healthcheck != nil {
		hc := *s.Healthcheck
		hc.Test = slices.Clone(s.Healthcheck.Test)
		spec.Healthcheck = &hc
	}
	spec.Labels = maps.Clone(s.Labels)
	if s.LogDriver != nil {
		logDriver := *s.LogDriver
		if s.LogDriver.Options != nil {
			logDriver.Options = maps.Clone(s.LogDriver.Options)
		}
		spec.LogDriver = &logDriver
	}
	if s.Volumes != nil {
		spec.Volumes = make([]string, len(s.Volumes))
		copy(spec.Volumes, s.Volumes)
	}
	if s.VolumeMounts != nil {
		spec.VolumeMounts = make([]VolumeMount, len(s.VolumeMounts))
		copy(spec.VolumeMounts, s.VolumeMounts)
	}
	if s.ConfigMounts != nil {
		spec.ConfigMounts = make([]ConfigMount, len(s.ConfigMounts))
		for i, cm := range s.ConfigMounts {
			spec.ConfigMounts[i] = cm.Clone()
		}
	}
	if s.Sysctls != nil {
		spec.Sysctls = make(map[string]string, len(s.Sysctls))
		maps.Copy(spec.Sysctls, s.Sysctls)
	}
	if s.Resources.Ulimits != nil {
		spec.Resources.Ulimits = maps.Clone(s.Resources.Ulimits)
	}
	if s.Resources.Devices != nil {
		spec.Resources.Devices = slices.Clone(s.Resources.Devices)
	}
	if s.Resources.DeviceReservations != nil {
		spec.Resources.DeviceReservations = slices.Clone(s.Resources.DeviceReservations)
	}

	return spec
}

// ValidateLabelKeys checks that label keys are non-empty and don't contain whitespace.
func ValidateLabelKeys(labels map[string]string) error {
	for k := range labels {
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("label key must not be empty")
		}
		if strings.ContainsFunc(k, unicode.IsSpace) {
			return fmt.Errorf("label '%s' must not contain whitespace", k)
		}
	}
	return nil
}

// ValidateLabels checks that label keys are valid and don't use the reserved Uncloud prefixes. Use it for labels
// provided by users and for container labels.
func ValidateLabels(labels map[string]string) error {
	if err := ValidateLabelKeys(labels); err != nil {
		return err
	}
	for k := range labels {
		if strings.HasPrefix(k, LabelReservedPrefix) || strings.HasPrefix(k, LabelDaemonReservedPrefix) {
			return fmt.Errorf("label '%s' cannot use the reserved prefix '%s' or '%s'",
				k, LabelReservedPrefix, LabelDaemonReservedPrefix)
		}
	}
	return nil
}

type EnvVars map[string]string

// ToSlice converts the environment variables to a slice of strings in the format "key=value".
func (e EnvVars) ToSlice() []string {
	env := make([]string, 0, len(e))
	for k, v := range e {
		if k == "" {
			continue
		}
		env = append(env, fmt.Sprintf("%s=%s", k, v))
	}
	return env
}

// HealthcheckSpec defines the health check configuration for a container.
type HealthcheckSpec struct {
	// Test is the command used to check health.
	// Formats: ["CMD", args...], ["CMD-SHELL", "command"], or ["NONE"] to disable.
	Test []string `json:",omitempty"`
	// Interval is the time between health checks.
	// Zero means to inherit the value from the image or use the Docker default (30s) if not defined in the image.
	Interval time.Duration `json:",omitempty"`
	// Timeout is how long to wait before considering the checck to have hung.
	Timeout time.Duration `json:",omitempty"`
	// StartPeriod is the initialisation time for a container before the retries start to count down.
	StartPeriod time.Duration `json:",omitempty"`
	// StartInterval is the time between health checks during the start period.
	StartInterval time.Duration `json:",omitempty"`
	// Retries is the number of consecutive failures needed to consider a container unhealthy.
	Retries uint `json:",omitempty"`
	// Disable disables the health check defined in the image. true is equivalent to setting Test to ["NONE"].
	Disable bool `json:",omitempty"`
}

type LogDriver struct {
	// Name of the logging driver to use.
	Name string
	// Options is the configuration options to pass to the logging driver.
	Options map[string]string
}

// PreDeployHook defines a command to run in a temporary container before deploying the service.
// The container uses the service's image and inherits its configuration (env, volumes, placement).
// It must exit successfully (code 0) for the deployment to proceed.
type PreDeployHook struct {
	// Command to execute in the container.
	Command []string
	// Env defines additional environment variables for the container, merged with the service's environment variables.
	Env EnvVars `json:",omitempty"`
	// Privileged overrides the container's privileged mode. nil means inherit from the service.
	Privileged *bool `json:",omitempty"`
	// Timeout is the maximum duration to wait for the command to complete. On timeout, the container is stopped
	// and the deployment fails. If nil, a default timeout is used.
	Timeout *time.Duration `json:",omitempty"`
	// User to run the command as. If empty, the service user is used. Format: user|UID[:group|GID].
	User string `json:",omitempty"`
}

func (h *PreDeployHook) Validate() error {
	if len(h.Command) == 0 {
		return fmt.Errorf("pre-deploy hook command is required")
	}
	return nil
}

func (h *PreDeployHook) Clone() *PreDeployHook {
	if h == nil {
		return nil
	}

	hook := *h
	hook.Command = slices.Clone(h.Command)
	hook.Env = maps.Clone(h.Env)

	return &hook
}

func (h *PreDeployHook) Equals(other *PreDeployHook) bool {
	return cmp.Equal(h, other, cmpopts.EquateEmpty())
}

// UpdateConfig configures how a service is updated during a deployment.
type UpdateConfig struct {
	// Order specifies the order of operations during an update.
	// Valid values are "start-first" (default for stateless services) and "stop-first" (default for services with
	// volumes). Empty value means the strategy will determine the order based on service characteristics.
	Order string `json:",omitempty"`
	// MonitorPeriod is how long to wait after starting a container before checking that it's still running
	// and not restarting. Containers with a health check that become healthy before the period ends succeed early.
	// nil means use the default api.DefaultHealthMonitorPeriod.
	// Zero skips the monitoring and checks the container's health immediately after starting.
	MonitorPeriod *time.Duration `json:",omitempty"`
}

type RunServiceResponse struct {
	ID   string
	Name string
}

type Service struct {
	ID   string
	Name string
	Mode string
	// Containers is the regular long-running service containers.
	Containers []MachineServiceContainer
	// HookContainers are one-shot containers for deployment hooks (e.g. pre-deploy).
	HookContainers []MachineServiceContainer
}

type MachineServiceContainer struct {
	MachineID   string
	MachineName string
	Container   ServiceContainer
}

// FindContainer returns the service container by exact name, ID, or unique ID prefix.
// Returns ErrNotFound if no container matches, or an error if an ID prefix matches more than one container.
func (s *Service) FindContainer(nameOrID string) (MachineServiceContainer, error) {
	var prefixMatches []MachineServiceContainer
	for _, c := range append(s.Containers, s.HookContainers...) {
		if c.Container.ID == nameOrID || c.Container.Name == nameOrID {
			return c, nil
		}
		if strings.HasPrefix(c.Container.ID, nameOrID) {
			prefixMatches = append(prefixMatches, c)
		}
	}

	if len(prefixMatches) == 1 {
		return prefixMatches[0], nil
	}
	if len(prefixMatches) > 1 {
		return MachineServiceContainer{}, fmt.Errorf("multiple containers found with ID prefix '%s'", nameOrID)
	}

	return MachineServiceContainer{}, ErrNotFound
}

// Spec returns the service spec derived from its containers.
// Containers may have different specs, for example, after a failed deployment. The result is the spec of the newest
// running container, or the newest container if none are running. Replicas is set to the actual number of containers
// for a replicated service.
func (s *Service) Spec() ServiceSpec {
	if len(s.Containers) == 0 {
		return ServiceSpec{}
	}

	isRunning := func(c MachineServiceContainer) bool {
		return c.Container.State.Running && !c.Container.State.Paused
	}
	selected := slices.MaxFunc(s.Containers, func(a, b MachineServiceContainer) int {
		if aRunning, bRunning := isRunning(a), isRunning(b); aRunning != bRunning {
			if aRunning {
				return 1
			}
			return -1
		}
		return a.Container.CreatedTime().Compare(b.Container.CreatedTime())
	})

	spec := selected.Container.ServiceSpec.Clone()
	// The replicas stored in a container spec go stale when the service is scaled without recreating the container.
	if spec.Mode == ServiceModeReplicated {
		spec.Replicas = uint(len(s.Containers))
	}
	return spec
}

// MachineIDs returns a list of unique machine IDs where the service containers are running.
func (s *Service) MachineIDs() []string {
	ids := mapset.NewSet[string]()
	for _, mc := range s.Containers {
		ids.Add(mc.MachineID)
	}

	return ids.ToSlice()
}

// Images returns a sorted list of unique images used by the service containers.
func (s *Service) Images() []string {
	images := make(map[string]struct{})
	for _, ctr := range s.Containers {
		images[ctr.Container.Config.Image] = struct{}{}
	}
	return slices.Sorted(maps.Keys(images))
}

// Endpoints returns the exposed HTTP and HTTPS endpoints of the service.
func (s *Service) Endpoints() []string {
	endpoints := make(map[string]struct{})

	// Container specs may differ between containers in the same service, e.g. during a rolling update,
	// so we need to collect all unique endpoints.
	for _, ctr := range s.Containers {
		ports, err := ctr.Container.ServicePorts()
		if err != nil {
			continue
		}

		for _, port := range ports {
			protocol := ""
			switch port.Protocol {
			case ProtocolHTTP:
				protocol = "http"
			case ProtocolHTTPS:
				protocol = "https"
			default:
				continue
			}

			if port.Hostname == "" {
				// There shouldn't be http(s) ports without a hostname but just in case ignore them.
				continue
			}

			endpoint := fmt.Sprintf("%s://%s", protocol, port.Hostname)
			if port.PublishedPort != 0 {
				// For non-standard ports (80/443), include the port in the URL.
				if !(port.Protocol == ProtocolHTTP && port.PublishedPort == 80) &&
					!(port.Protocol == ProtocolHTTPS && port.PublishedPort == 443) {
					endpoint += fmt.Sprintf(":%d", port.PublishedPort)
				}
			}

			endpoint += fmt.Sprintf(" → :%d", port.ContainerPort)
			endpoints[endpoint] = struct{}{}
		}
	}

	return slices.Sorted(maps.Keys(endpoints))
}

func ServiceFromProto(s *pb.Service) (Service, error) {
	var err error
	containers := make([]MachineServiceContainer, len(s.Containers))
	for i, sc := range s.Containers {
		containers[i], err = machineContainerFromProto(sc)
		if err != nil {
			return Service{}, err
		}
	}

	return Service{
		ID:         s.Id,
		Name:       s.Name,
		Mode:       s.Mode,
		Containers: containers,
	}, nil
}

func machineContainerFromProto(sc *pb.Service_Container) (MachineServiceContainer, error) {
	var c Container
	if err := json.Unmarshal(sc.Container, &c); err != nil {
		return MachineServiceContainer{}, fmt.Errorf("unmarshal container: %w", err)
	}

	return MachineServiceContainer{
		MachineID: sc.MachineId,
		Container: ServiceContainer{Container: c},
	}, nil
}
