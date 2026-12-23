package scheduler

import (
	"testing"

	"github.com/docker/docker/api/types/mount"
	"github.com/psviderski/uncloud/api/pb"
	"github.com/psviderski/uncloud/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A volume that specifies driver options without a driver name uses the default local driver. Once the volume is
// scheduled on a machine, the machine must still satisfy the service volumes constraint.
func TestVolumesConstraint_ScheduledVolumeWithDriverOptionsAndNoDriverName(t *testing.T) {
	spec := api.ServiceSpec{
		Name: "web",
		Container: api.ContainerSpec{
			Image:        "nginx",
			VolumeMounts: []api.VolumeMount{{VolumeName: "data", ContainerPath: "/data"}},
		},
		Volumes: []api.VolumeSpec{{
			Name: "data",
			Type: api.VolumeTypeVolume,
			VolumeOptions: &api.VolumeOptions{
				Name:   "data",
				Driver: &mount.Driver{Options: map[string]string{"type": "tmpfs", "device": "tmpfs"}},
			},
		}},
	}
	state := &ClusterState{Machines: []*Machine{{Info: &pb.MachineInfo{Id: "m1", Name: "m1"}}}}

	volScheduler, err := NewVolumeScheduler(state, []api.ServiceSpec{spec})
	require.NoError(t, err)
	scheduled, err := volScheduler.Schedule()
	require.NoError(t, err)
	require.Len(t, scheduled["m1"], 1)

	machines, err := NewServiceScheduler(state, spec).EligibleMachines()
	require.NoError(t, err)
	require.Len(t, machines, 1)
	assert.Equal(t, "m1", machines[0].Info.Id)
}
