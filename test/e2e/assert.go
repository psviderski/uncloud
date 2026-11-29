package e2e

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/go-connections/nat"
	machinedocker "github.com/psviderski/uncloud/internal/machine/docker"
	"github.com/psviderski/uncloud/pkg/api"
	"github.com/psviderski/uncloud/pkg/client/deploy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertServiceMatchesSpec(t *testing.T, svc api.Service, spec api.ServiceSpec) {
	spec = spec.SetDefaults()
	assert.Equal(t, spec.Name, svc.Name)

	if svc.Mode == api.ServiceModeReplicated {
		assert.Equal(t, api.ServiceModeReplicated, spec.Mode)
		assert.Len(t, svc.Containers, int(spec.Replicas), "Expected %d replicas", spec.Replicas)
	} else {
		assert.Equal(t, spec.Mode, svc.Mode)
	}

	for _, mc := range svc.Containers {
		assertContainerMatchesSpec(t, mc.Container, spec)
	}

	if spec.PreDeploy != nil {
		assertHookContainersMatchSpec(t, svc, spec)
	}
}

func assertContainerMatchesSpec(t *testing.T, ctr api.ServiceContainer, spec api.ServiceSpec) {
	desiredSpec := spec.SetDefaults()
	status := deploy.EvalContainerChange(ctr, desiredSpec)
	assert.Equal(t, deploy.ContainerUpToDate, status)
	spec = renderRuntimeTemplatesForContainer(t, desiredSpec, ctr.Name)

	// Verify labels.
	assert.True(t, api.ValidateServiceID(ctr.Config.Labels[api.LabelServiceID]))
	assert.Equal(t, spec.Name, ctr.Config.Labels[api.LabelServiceName])
	assert.Equal(t, spec.Mode, ctr.Config.Labels[api.LabelServiceMode])
	assert.Contains(t, ctr.Config.Labels, api.LabelManaged)
	for k, v := range spec.Container.Labels {
		assert.Equal(t, v, ctr.Config.Labels[k], "Expected container label '%s'", k)
	}

	// Command and Entrypoint can only be compared if they are set in the spec.
	// Otherwise, the container takes them from the image.
	if spec.Container.Command != nil {
		assert.EqualValues(t, spec.Container.Command, ctr.Config.Cmd)
	}
	if spec.Container.Entrypoint != nil {
		assert.EqualValues(t, spec.Container.Entrypoint, ctr.Config.Entrypoint)
	}

	expectedEnvs := spec.Container.Env.ToSlice()
	for _, env := range expectedEnvs {
		assert.Contains(t, ctr.Config.Env, env)
	}

	// Healthcheck can only be compared if set in the spec. Otherwise, the container inherits it from the image.
	if spec.Container.Healthcheck != nil {
		hc := spec.Container.Healthcheck
		require.NotNil(t, ctr.Config.Healthcheck)
		if hc.Disable {
			assert.Equal(t, []string{"NONE"}, ctr.Config.Healthcheck.Test)
		} else {
			// Only compare fields that are explicitly set in the spec as unset fields inherit their values
			// from the image.
			if hc.Test != nil {
				assert.EqualValues(t, hc.Test, ctr.Config.Healthcheck.Test)
			}
			if hc.Interval != 0 {
				assert.Equal(t, hc.Interval, ctr.Config.Healthcheck.Interval)
			}
			if hc.Timeout != 0 {
				assert.Equal(t, hc.Timeout, ctr.Config.Healthcheck.Timeout)
			}
			if hc.StartPeriod != 0 {
				assert.Equal(t, hc.StartPeriod, ctr.Config.Healthcheck.StartPeriod)
			}
			if hc.StartInterval != 0 {
				assert.Equal(t, hc.StartInterval, ctr.Config.Healthcheck.StartInterval)
			}
			if hc.Retries != 0 {
				assert.Equal(t, int(hc.Retries), ctr.Config.Healthcheck.Retries)
			}
		}
	}

	assert.Equal(t, spec.Container.Image, ctr.Config.Image)
	assert.Equal(t, spec.Container.Init, ctr.HostConfig.Init)
	assert.True(t, strings.HasPrefix(ctr.Name, spec.Name+"-"))

	if spec.Container.LogDriver != nil {
		assert.Equal(t, spec.Container.LogDriver.Name, ctr.HostConfig.LogConfig.Type)
		assert.Equal(t, spec.Container.LogDriver.Options, ctr.HostConfig.LogConfig.Config)
	}
	assert.Equal(t, spec.Container.Privileged, ctr.HostConfig.Privileged)
	// Docker reports its default runtime when none is set, so only check an explicit one.
	if spec.Container.Runtime != "" {
		assert.Equal(t, spec.Container.Runtime, ctr.HostConfig.Runtime)
	}
	// Compute resources.
	assert.Equal(t, spec.Container.Resources.CPU, ctr.HostConfig.Resources.NanoCPUs)
	assert.Equal(t, spec.Container.Resources.Memory, ctr.HostConfig.Resources.Memory)
	assert.Equal(t, spec.Container.Resources.MemoryReservation, ctr.HostConfig.Resources.MemoryReservation)

	// If User is not set, the default user in the image is used so we can't easily assert it.
	if spec.Container.User != "" {
		assert.Equal(t, spec.Container.User, ctr.Config.User)
	}

	assert.Empty(t, ctr.HostConfig.Binds, "Expected empty binds as all volumes should be mapped to mounts")
	assert.ElementsMatch(t, spec.Container.Volumes, ctr.HostConfig.Binds)
	assertContainerMountsMatchSpec(t, ctr.HostConfig.Mounts, spec)

	// Compare host ports.
	portBindings := make(nat.PortMap)
	for _, p := range spec.Ports {
		if p.Mode != api.PortModeHost {
			continue
		}

		port, err := nat.NewPort(p.Protocol, strconv.Itoa(int(p.ContainerPort)))
		assert.NoError(t, err)

		binding := nat.PortBinding{HostPort: strconv.Itoa(int(p.PublishedPort))}
		if p.HostIP.IsValid() {
			binding.HostIP = p.HostIP.String()
		}
		portBindings[port] = append(portBindings[port], binding)
	}
	assert.Equal(t, portBindings, ctr.HostConfig.PortBindings)

	assert.Equal(t, container.RestartPolicy{
		Name:              container.RestartPolicyUnlessStopped,
		MaximumRetryCount: 0,
	}, ctr.HostConfig.RestartPolicy)

	// Verify network settings.
	assert.Len(t, ctr.NetworkSettings.Networks, 1)
	assert.Contains(t, ctr.NetworkSettings.Networks, machinedocker.NetworkName)
}

// assertHookContainersMatchSpec validates that hook containers in the service match the pre-deploy hook spec.
func assertHookContainersMatchSpec(t *testing.T, svc api.Service, spec api.ServiceSpec) {
	t.Helper()
	require.NotEmpty(t, svc.HookContainers, "Expected at least one hook container")

	desiredSpec := spec
	for _, mc := range svc.HookContainers {
		ctr := mc.Container
		spec := renderRuntimeTemplatesForContainer(t, desiredSpec, ctr.Name)

		// Verify labels.
		assert.True(t, api.ValidateServiceID(ctr.Config.Labels[api.LabelServiceID]))
		assert.Equal(t, spec.Name, ctr.Config.Labels[api.LabelServiceName])
		assert.Equal(t, api.LabelHookPreDeploy, ctr.Config.Labels[api.LabelHook])
		assert.Contains(t, ctr.Config.Labels, api.LabelManaged)
		assert.NotContains(t, ctr.Config.Labels, api.LabelServiceMode,
			"Hook containers should not have the service mode label")

		assert.EqualValues(t, spec.PreDeploy.Command, ctr.Config.Cmd)
		if spec.Container.Entrypoint != nil {
			assert.EqualValues(t, spec.Container.Entrypoint, ctr.Config.Entrypoint)
		}

		// Service env vars are inherited by hook containers.
		for _, env := range spec.Container.Env.ToSlice() {
			assert.Contains(t, ctr.Config.Env, env)
		}
		// Hook-specific env vars.
		for _, env := range spec.PreDeploy.Env.ToSlice() {
			assert.Contains(t, ctr.Config.Env, env)
		}
		assert.Contains(t, ctr.Config.Env, "UNCLOUD_HOOK_PRE_DEPLOY=true")

		assert.Equal(t, spec.Container.Image, ctr.Config.Image)
		assert.Equal(t, spec.Container.Init, ctr.HostConfig.Init)
		assert.True(t, strings.HasPrefix(ctr.Name, spec.Name+"-pre-deploy-"),
			"Hook container name %q should start with %q", ctr.Name, spec.Name+"-pre-deploy-")

		// Privileged is overridden by PreDeploy.Privileged if set, otherwise inherited from the service.
		if spec.PreDeploy.Privileged != nil {
			assert.Equal(t, *spec.PreDeploy.Privileged, ctr.HostConfig.Privileged)
		} else {
			assert.Equal(t, spec.Container.Privileged, ctr.HostConfig.Privileged)
		}

		// User is overridden by PreDeploy.User if set.
		if spec.PreDeploy.User != "" {
			assert.Equal(t, spec.PreDeploy.User, ctr.Config.User)
		} else if spec.Container.User != "" {
			assert.Equal(t, spec.Container.User, ctr.Config.User)
		}

		// Compute resources.
		assert.Equal(t, spec.Container.Resources.CPU, ctr.HostConfig.Resources.NanoCPUs)
		assert.Equal(t, spec.Container.Resources.Memory, ctr.HostConfig.Resources.Memory)
		assert.Equal(t, spec.Container.Resources.MemoryReservation, ctr.HostConfig.Resources.MemoryReservation)

		// Hook-specific overrides: disabled restart, disabled healthcheck, no ports.
		assert.Equal(t, container.RestartPolicy{Name: container.RestartPolicyDisabled}, ctr.HostConfig.RestartPolicy)
		require.NotNil(t, ctr.Config.Healthcheck)
		assert.Equal(t, []string{"NONE"}, ctr.Config.Healthcheck.Test)
		assert.Empty(t, ctr.HostConfig.PortBindings)

		assert.False(t, ctr.State.Running, "Hook container should not be running")
		assert.Equal(t, 0, ctr.State.ExitCode, "Hook container should exit with code 0")

		assertContainerMountsMatchSpec(t, ctr.HostConfig.Mounts, spec)

		// Verify network settings.
		assert.Len(t, ctr.NetworkSettings.Networks, 1)
		assert.Contains(t, ctr.NetworkSettings.Networks, machinedocker.NetworkName)
	}
}

func renderRuntimeTemplatesForContainer(
	t *testing.T, spec api.ServiceSpec, containerName string,
) api.ServiceSpec {
	t.Helper()

	renderedSpec, err := spec.RenderRuntimeTemplates(api.RuntimeTemplateContext{
		Container: api.RuntimeTemplateContainerContext{Name: containerName},
	})
	require.NoError(t, err)

	return renderedSpec
}

func assertContainerMountsMatchSpec(t *testing.T, mounts []mount.Mount, spec api.ServiceSpec) {
	expectedMounts, err := machinedocker.ToDockerMounts(spec.Volumes, spec.Container.VolumeMounts)
	require.NoError(t, err)

	sortMounts(mounts)
	sortMounts(expectedMounts)

	assert.Len(t, mounts, len(expectedMounts), "Expected %d mounts", len(expectedMounts))
	for i, m := range mounts {
		// The mount generated from the spec may not define the driver which means to use the default driver
		// if creating a new volume or mounting an existing one no matter what its driver is.
		// So skip driver comparison if the driver is not set in the spec.
		if expectedMounts[i].VolumeOptions != nil && expectedMounts[i].VolumeOptions.DriverConfig == nil &&
			m.VolumeOptions != nil {
			expectedMounts[i].VolumeOptions.DriverConfig = m.VolumeOptions.DriverConfig
		}
		assert.Equal(t, expectedMounts[i], m,
			"Expected mount type=%s,src=%s,dst=%s to match spec", m.Type, m.Source, m.Target)
	}
}

func sortMounts(mounts []mount.Mount) {
	slices.SortFunc(mounts, func(a, b mount.Mount) int {
		return strings.Compare(a.Target, b.Target)
	})
}

// serviceContainersByMachine returns a map of machine ID to service containers on that machine.
func serviceContainersByMachine(svc api.Service) map[string][]api.ServiceContainer {
	containers := make(map[string][]api.ServiceContainer)
	for _, c := range svc.Containers {
		containers[c.MachineID] = append(containers[c.MachineID], c.Container)
	}
	return containers
}

func serviceMachines(svc api.Service) mapset.Set[string] {
	machines := mapset.NewSet[string]()
	for _, c := range svc.Containers {
		machines.Add(c.MachineID)
	}

	return machines
}

func serviceContainerIDs(svc api.Service) mapset.Set[string] {
	ids := mapset.NewSet[string]()
	for _, c := range svc.Containers {
		ids.Add(c.Container.ID)
	}
	return ids
}
