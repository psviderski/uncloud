package client

import (
	"context"
	"testing"

	"github.com/containerd/platforms"
	"github.com/docker/compose/v2/pkg/progress"
	"github.com/docker/docker/api/types/image"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/psviderski/uncloud/api/pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalImagePlatforms(t *testing.T) {
	t.Parallel()

	t.Run("single platform inspect normalizes variant", func(t *testing.T) {
		t.Parallel()

		got := localImagePlatforms(image.InspectResponse{
			Os:           "linux",
			Architecture: "arm64",
			Variant:      "v8",
		}, nil)

		require.Equal(t, []ocispec.Platform{{
			OS:           "linux",
			Architecture: "arm64",
		}}, got)
		assert.Equal(t, "linux/arm64", platforms.Format(got[0]))
	})

	t.Run("multi-platform manifests are filtered deduplicated and sorted", func(t *testing.T) {
		t.Parallel()

		// Top-level OS/Arch must not be mixed in once manifests yield platforms.
		got := localImagePlatforms(image.InspectResponse{
			Os:           "windows",
			Architecture: "amd64",
			Manifests: []image.ManifestSummary{
				{
					Kind:      image.ManifestKindImage,
					Available: true,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "linux", Architecture: "arm64", Variant: "v8",
					}},
				},
				{
					Kind:      image.ManifestKindImage,
					Available: false,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "linux", Architecture: "s390x",
					}},
				},
				{
					Kind:      image.ManifestKindAttestation,
					Available: true,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "linux", Architecture: "ppc64le",
					}},
				},
				{
					Kind:      image.ManifestKindUnknown,
					Available: true,
				},
				{
					Kind:      image.ManifestKindImage,
					Available: true,
					ImageData: nil,
				},
				{
					Kind:      image.ManifestKindImage,
					Available: true,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "", Architecture: "amd64",
					}},
				},
				{
					Kind:      image.ManifestKindImage,
					Available: true,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "linux", Architecture: "amd64",
					}},
				},
				{
					Kind:      image.ManifestKindImage,
					Available: true,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "linux", Architecture: "amd64",
					}},
				},
			},
		}, nil)

		require.Equal(t, []ocispec.Platform{
			{OS: "linux", Architecture: "amd64"},
			{OS: "linux", Architecture: "arm64"},
		}, got)
	})

	t.Run("unusable manifests fall back to os and architecture", func(t *testing.T) {
		t.Parallel()

		got := localImagePlatforms(image.InspectResponse{
			Os:           "linux",
			Architecture: "arm64",
			Variant:      "v8",
			Manifests: []image.ManifestSummary{
				{
					Kind:      image.ManifestKindAttestation,
					Available: true,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "linux", Architecture: "amd64",
					}},
				},
				{
					Kind:      image.ManifestKindImage,
					Available: false,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "linux", Architecture: "amd64",
					}},
				},
			},
		}, nil)

		require.Equal(t, []ocispec.Platform{{
			OS:           "linux",
			Architecture: "arm64",
		}}, got)
	})

	t.Run("requested platform overrides inspect", func(t *testing.T) {
		t.Parallel()

		requested := ocispec.Platform{OS: "Linux", Architecture: "x86_64"}
		got := localImagePlatforms(image.InspectResponse{
			Os:           "linux",
			Architecture: "arm64",
			Variant:      "v8",
			Manifests: []image.ManifestSummary{
				{
					Kind:      image.ManifestKindImage,
					Available: true,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "linux", Architecture: "arm64",
					}},
				},
			},
		}, &requested)

		require.Equal(t, []ocispec.Platform{{
			OS:           "linux",
			Architecture: "amd64",
		}}, got)

		arm := ocispec.Platform{OS: "linux", Architecture: "arm64", Variant: "v8"}
		got = localImagePlatforms(image.InspectResponse{}, &arm)
		require.Equal(t, []ocispec.Platform{{
			OS:           "linux",
			Architecture: "arm64",
		}}, got)
	})

	t.Run("missing os or architecture", func(t *testing.T) {
		t.Parallel()

		require.Empty(t, localImagePlatforms(image.InspectResponse{}, nil))
		require.Empty(t, localImagePlatforms(image.InspectResponse{Os: "linux"}, nil))
		require.Empty(t, localImagePlatforms(image.InspectResponse{Architecture: "amd64"}, nil))
		require.Empty(t, localImagePlatforms(image.InspectResponse{
			Manifests: []image.ManifestSummary{
				{
					Kind:      image.ManifestKindImage,
					Available: true,
					ImageData: &image.ImageProperties{Platform: ocispec.Platform{
						OS: "linux", Architecture: "",
					}},
				},
			},
		}, nil))
	})
}

func TestMachinePlatform(t *testing.T) {
	t.Parallel()

	_, ok := machinePlatform(nil)
	assert.False(t, ok)

	_, ok = machinePlatform(&pb.MachineInfo{})
	assert.False(t, ok)

	plat, ok := machinePlatform(&pb.MachineInfo{Arch: "aarch64"})
	require.True(t, ok)
	assert.Equal(t, "linux/arm64", platforms.Format(plat))

	plat, ok = machinePlatform(&pb.MachineInfo{Arch: "amd64"})
	require.True(t, ok)
	assert.Equal(t, ocispec.Platform{OS: "linux", Architecture: "amd64"}, plat)
}

func TestIsImageCompatibleWithMachine(t *testing.T) {
	t.Parallel()

	arm64v8 := []ocispec.Platform{{OS: "linux", Architecture: "arm64", Variant: "v8"}}

	t.Run("arm64 image matches arm64 machine only", func(t *testing.T) {
		t.Parallel()

		ok, plat := isImageCompatibleWithMachine(arm64v8, &pb.MachineInfo{Arch: "arm64"})
		assert.True(t, ok)
		assert.Equal(t, "linux/arm64", platforms.Format(plat))

		ok, plat = isImageCompatibleWithMachine(arm64v8, &pb.MachineInfo{Arch: "amd64"})
		assert.False(t, ok)
		assert.Equal(t, "linux/amd64", platforms.Format(plat))
	})

	t.Run("multi-platform image matches each machine", func(t *testing.T) {
		t.Parallel()

		multi := []ocispec.Platform{
			{OS: "linux", Architecture: "amd64"},
			{OS: "linux", Architecture: "arm64"},
		}
		for _, arch := range []string{"amd64", "arm64"} {
			ok, plat := isImageCompatibleWithMachine(multi, &pb.MachineInfo{Arch: arch})
			assert.True(t, ok, arch)
			assert.Equal(t, "linux/"+arch, platforms.Format(plat))
		}
	})

	t.Run("windows image does not match linux machine", func(t *testing.T) {
		t.Parallel()

		ok, plat := isImageCompatibleWithMachine(
			[]ocispec.Platform{{OS: "windows", Architecture: "amd64"}},
			&pb.MachineInfo{Arch: "amd64"},
		)
		assert.False(t, ok)
		assert.Equal(t, "linux/amd64", platforms.Format(plat))
	})

	t.Run("unknown platform info is compatible", func(t *testing.T) {
		t.Parallel()

		ok, _ := isImageCompatibleWithMachine(arm64v8, &pb.MachineInfo{Arch: ""})
		assert.True(t, ok)

		ok, _ = isImageCompatibleWithMachine(arm64v8, nil)
		assert.True(t, ok)

		ok, _ = isImageCompatibleWithMachine(nil, &pb.MachineInfo{Arch: "amd64"})
		assert.True(t, ok)

		ok, _ = isImageCompatibleWithMachine([]ocispec.Platform{}, &pb.MachineInfo{Arch: "amd64"})
		assert.True(t, ok)
	})
}

func TestFilterCompatibleMachines(t *testing.T) {
	t.Parallel()

	arm64Image := localImagePlatforms(image.InspectResponse{
		Os: "linux", Architecture: "arm64", Variant: "v8",
	}, nil)
	multiImage := localImagePlatforms(image.InspectResponse{
		Manifests: []image.ManifestSummary{
			{
				Kind:      image.ManifestKindImage,
				Available: true,
				ImageData: &image.ImageProperties{Platform: ocispec.Platform{OS: "linux", Architecture: "arm64", Variant: "v8"}},
			},
			{
				Kind:      image.ManifestKindImage,
				Available: true,
				ImageData: &image.ImageProperties{Platform: ocispec.Platform{OS: "linux", Architecture: "amd64"}},
			},
		},
	}, nil)

	arm := &pb.MachineInfo{Name: "arm-1", Arch: "arm64"}
	amd1 := &pb.MachineInfo{Name: "amd-1", Arch: "amd64"}
	amd2 := &pb.MachineInfo{Name: "amd-2", Arch: "amd64"}

	t.Run("mixed cluster keeps the compatible machine", func(t *testing.T) {
		t.Parallel()

		rec := &recordingProgressWriter{}
		ctx := progress.WithContextWriter(context.Background(), rec)
		got, err := filterCompatibleMachines(ctx, "app:latest", []*pb.MachineInfo{arm, amd1, amd2}, arm64Image)
		require.NoError(t, err)
		require.Equal(t, []*pb.MachineInfo{arm}, got)

		require.Len(t, rec.events, 2)
		wantText := "(incompatible platform: image linux/arm64, machine linux/amd64)"
		for i, m := range []*pb.MachineInfo{amd1, amd2} {
			assert.Equal(t, pushImageEventID("app:latest", m.Name), rec.events[i].ID)
			assert.Equal(t, progress.Warning, rec.events[i].Status)
			assert.Equal(t, "Skipped", rec.events[i].StatusText)
			assert.Equal(t, wantText, rec.events[i].Text)
			assert.Contains(t, rec.events[i].ID, m.Name)
			assert.Contains(t, rec.events[i].Text, "linux/arm64")
			assert.Contains(t, rec.events[i].Text, "linux/amd64")
		}
	})

	t.Run("all machines incompatible", func(t *testing.T) {
		t.Parallel()

		rec := &recordingProgressWriter{}
		ctx := progress.WithContextWriter(context.Background(), rec)
		got, err := filterCompatibleMachines(ctx, "app:latest", []*pb.MachineInfo{amd1, amd2}, arm64Image)
		require.Empty(t, got)
		require.EqualError(t, err, "image 'app:latest' (linux/arm64) is not compatible with any target machine")

		require.Len(t, rec.events, 2)
		wantText := "(incompatible platform: image linux/arm64, machine linux/amd64)"
		for i, m := range []*pb.MachineInfo{amd1, amd2} {
			assert.Equal(t, pushImageEventID("app:latest", m.Name), rec.events[i].ID)
			assert.Equal(t, progress.Warning, rec.events[i].Status)
			assert.Equal(t, "Skipped", rec.events[i].StatusText)
			assert.Equal(t, wantText, rec.events[i].Text)
			assert.Contains(t, rec.events[i].ID, m.Name)
		}

		// No writer in the context. ContextWriter is a no-op and must not panic.
		got, err = filterCompatibleMachines(context.Background(), "app:latest", []*pb.MachineInfo{amd1}, arm64Image)
		require.Empty(t, got)
		require.EqualError(t, err, "image 'app:latest' (linux/arm64) is not compatible with any target machine")
	})

	t.Run("multi-platform image is pushed to every machine", func(t *testing.T) {
		t.Parallel()

		rec := &recordingProgressWriter{}
		ctx := progress.WithContextWriter(context.Background(), rec)
		got, err := filterCompatibleMachines(ctx, "app:latest", []*pb.MachineInfo{arm, amd1, amd2}, multiImage)
		require.NoError(t, err)
		require.Equal(t, []*pb.MachineInfo{arm, amd1, amd2}, got)
		assert.Empty(t, rec.events)
	})

	t.Run("unknown machine arch is not skipped", func(t *testing.T) {
		t.Parallel()

		legacy := &pb.MachineInfo{Name: "legacy", Arch: ""}
		rec := &recordingProgressWriter{}
		ctx := progress.WithContextWriter(context.Background(), rec)
		got, err := filterCompatibleMachines(ctx, "app:latest", []*pb.MachineInfo{legacy, amd1}, arm64Image)
		require.NoError(t, err)
		require.Equal(t, []*pb.MachineInfo{legacy}, got)
		require.Len(t, rec.events, 1)
		assert.Equal(t, "Skipped", rec.events[0].StatusText)
		assert.Contains(t, rec.events[0].ID, "amd-1")
	})
}

func TestDockerAPISupportsImageManifests(t *testing.T) {
	t.Parallel()

	assert.False(t, dockerAPISupportsImageManifests("1.47"))
	assert.True(t, dockerAPISupportsImageManifests("1.48"))
	assert.True(t, dockerAPISupportsImageManifests("1.51"))
	assert.True(t, dockerAPISupportsImageManifests(""))
}

// recordingProgressWriter records progress events for tests.
type recordingProgressWriter struct {
	events []progress.Event
}

func (w *recordingProgressWriter) Start(context.Context) error { return nil }
func (w *recordingProgressWriter) Stop()                       {}
func (w *recordingProgressWriter) Event(e progress.Event)      { w.events = append(w.events, e) }
func (w *recordingProgressWriter) Events(events []progress.Event) {
	w.events = append(w.events, events...)
}
func (w *recordingProgressWriter) TailMsgf(string, ...interface{}) {}
