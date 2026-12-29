package api

import (
	"testing"

	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/volume"
	"github.com/stretchr/testify/assert"
)

func TestVolumeSpec_MatchesDockerVolume(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		spec     VolumeSpec
		vol      volume.Volume
		expected bool
	}{
		{
			name: "match with explicit local driver",
			spec: VolumeSpec{
				Type: VolumeTypeVolume,
				VolumeOptions: &VolumeOptions{
					Driver: &mount.Driver{
						Name: "local",
						Options: map[string]string{
							"foo": "bar",
						},
					},
				},
			},
			vol: volume.Volume{
				Driver: "local",
				Options: map[string]string{
					"foo": "bar",
				},
			},
			expected: true,
		},
		{
			name: "match with empty driver name in spec (implicit local)",
			spec: VolumeSpec{
				Type: VolumeTypeVolume,
				VolumeOptions: &VolumeOptions{
					Driver: &mount.Driver{
						Name: "", // Implicitly local
						Options: map[string]string{
							"foo": "bar",
						},
					},
				},
			},
			vol: volume.Volume{
				Driver: "local",
				Options: map[string]string{
					"foo": "bar",
				},
			},
			expected: true,
		},
		{
			name: "non-match with different driver options",
			spec: VolumeSpec{
				Type: VolumeTypeVolume,
				VolumeOptions: &VolumeOptions{
					Driver: &mount.Driver{
						Name: "local",
						Options: map[string]string{
							"foo": "baz",
						},
					},
				},
			},
			vol: volume.Volume{
				Driver: "local",
				Options: map[string]string{
					"foo": "bar",
				},
			},
			expected: false,
		},
		{
			name: "non-match with different driver name",
			spec: VolumeSpec{
				Type: VolumeTypeVolume,
				VolumeOptions: &VolumeOptions{
					Driver: &mount.Driver{
						Name: "custom",
						Options: map[string]string{
							"foo": "bar",
						},
					},
				},
			},
			vol: volume.Volume{
				Driver: "local",
				Options: map[string]string{
					"foo": "bar",
				},
			},
			expected: false,
		},
		{
			name: "match global volume created on another machine with unknown options",
			spec: VolumeSpec{
				Type: VolumeTypeVolume,
				VolumeOptions: &VolumeOptions{
					Driver: &mount.Driver{
						Name: "custom:latest",
						Options: map[string]string{
							"foo": "bar",
						},
					},
				},
			},
			vol: volume.Volume{
				Driver: "custom:latest",
				Scope:  "global",
			},
			expected: true,
		},
		{
			name: "non-match global volume with different driver options",
			spec: VolumeSpec{
				Type: VolumeTypeVolume,
				VolumeOptions: &VolumeOptions{
					Driver: &mount.Driver{
						Name: "custom:latest",
						Options: map[string]string{
							"foo": "baz",
						},
					},
				},
			},
			vol: volume.Volume{
				Driver: "custom:latest",
				Options: map[string]string{
					"foo": "bar",
				},
				Scope: "global",
			},
			expected: false,
		},
		{
			name: "non-match global volume with different driver name",
			spec: VolumeSpec{
				Type: VolumeTypeVolume,
				VolumeOptions: &VolumeOptions{
					Driver: &mount.Driver{
						Name: "custom:latest",
						Options: map[string]string{
							"foo": "bar",
						},
					},
				},
			},
			vol: volume.Volume{
				Driver: "another:latest",
				Scope:  "global",
			},
			expected: false,
		},
		{
			name: "non-match local volume without driver options",
			spec: VolumeSpec{
				Type: VolumeTypeVolume,
				VolumeOptions: &VolumeOptions{
					Driver: &mount.Driver{
						Name: "local",
						Options: map[string]string{
							"foo": "bar",
						},
					},
				},
			},
			vol: volume.Volume{
				Driver: "local",
				Scope:  "local",
			},
			expected: false,
		},
		{
			name: "match external volume without driver by name only",
			spec: VolumeSpec{
				Name: "external",
				Type: VolumeTypeVolume,
			},
			vol: volume.Volume{
				Name:   "external",
				Driver: "local",
				Options: map[string]string{
					"foo": "bar",
				},
			},
			expected: true,
		},
		{
			name: "non-match external volume by name",
			spec: VolumeSpec{
				Name: "unknown",
				Type: VolumeTypeVolume,
			},
			vol: volume.Volume{
				Name:   "external",
				Driver: "local",
				Options: map[string]string{
					"foo": "bar",
				},
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matches := tt.spec.MatchesDockerVolume(tt.vol)
			assert.Equal(t, tt.expected, matches)
		})
	}
}

func TestMatchesDockerVolumeDriver(t *testing.T) {
	tests := []struct {
		name      string
		driver    string
		volDriver string
		expected  bool
	}{
		{"built-in local driver", "local", "local", true},
		{"legacy plugin without tag", "custom", "custom", true},
		{"plugin or alias without tag", "custom", "custom:latest", true},
		{"plugin with explicit latest tag", "custom:latest", "custom:latest", true},
		{"plugin with repository", "vieux/sshfs", "vieux/sshfs:latest", true},
		{"plugin with default registry", "docker.io/vieux/sshfs", "vieux/sshfs:latest", true},
		{"plugin with registry port", "localhost:5000/custom", "localhost:5000/custom:latest", true},
		{"no tag doesn't match another tag", "custom", "custom:v1", false},
		{"different tags", "custom:v2", "custom:v1", false},
		{"different plugins", "custom", "another:latest", false},
		{"explicit tag doesn't match legacy plugin", "custom:latest", "custom", false},
		{"invalid image name matches exactly", "Custom", "Custom", true},
		{"invalid image name", "Custom", "custom:latest", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, matchesDockerVolumeDriver(tt.driver, tt.volDriver))
		})
	}
}
