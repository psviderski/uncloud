package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstallCmd(t *testing.T) {
	const scriptB64 = "SCRIPT_BASE64_PLACEHOLDER"

	tests := []struct {
		name                     string
		user                     string
		version                  string
		disablePublicIPDiscovery bool
		want                     string
	}{
		{
			name: "root",
			user: "root",
			want: "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | bash",
		},
		{
			name:    "root with version",
			user:    "root",
			version: "v1.2.3",
			want:    "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | UNCLOUD_VERSION=v1.2.3 bash",
		},
		{
			name: "nonroot",
			user: "nonroot",
			want: "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | sudo UNCLOUD_GROUP_ADD_USER=nonroot bash",
		},
		{
			name:    "nonroot with version",
			user:    "nonroot",
			version: "v1.2.3",
			want: "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | " +
				"sudo UNCLOUD_GROUP_ADD_USER=nonroot UNCLOUD_VERSION=v1.2.3 bash",
		},
		{
			name:                     "root without public IP discovery",
			user:                     "root",
			disablePublicIPDiscovery: true,
			want:                     "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | UNCLOUD_NO_PUBLIC_IP_DISCOVERY=true bash",
		},
		{
			name:                     "nonroot with version without public IP discovery",
			user:                     "nonroot",
			version:                  "v1.2.3",
			disablePublicIPDiscovery: true,
			want:                     "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | sudo UNCLOUD_GROUP_ADD_USER=nonroot UNCLOUD_VERSION=v1.2.3 UNCLOUD_NO_PUBLIC_IP_DISCOVERY=true bash",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, installCmd(scriptB64, tt.user, tt.version, tt.disablePublicIPDiscovery))
		})
	}
}

// discoveryExecutor runs the configuration script against an isolated directory and fake systemctl.
type discoveryExecutor struct {
	user    string
	command string
}

func (e *discoveryExecutor) Run(context.Context, string) (string, error) { return e.user, nil }
func (e *discoveryExecutor) Stream(_ context.Context, command string, _, _ io.Writer) error {
	e.command = command
	return nil
}
func (e *discoveryExecutor) Close() error { return nil }

func TestDisableRemotePublicIPDiscovery(t *testing.T) {
	for _, user := range []string{"root", "nonroot"} {
		t.Run(user, func(t *testing.T) {
			remote := &discoveryExecutor{user: user}
			require.NoError(t, disableRemotePublicIPDiscovery(context.Background(), remote))
			require.Equal(t, user != rootUser, strings.HasPrefix(remote.command, "sudo "))

			dir := t.TempDir()
			// Intercept systemctl to check that the setting exists before reload and restart.
			systemctl := `#!/bin/bash
set -eu
test "$(cat "$TEST_SYSTEMD_DIR/uncloud.service.d/public-ip-discovery.conf")" = $'[Service]\nEnvironment=UNCLOUD_NO_PUBLIC_IP_DISCOVERY=true'
echo "$*" >> "$TEST_SYSTEMD_DIR/calls"
`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "systemctl"), []byte(systemctl), 0o755))
			command := strings.TrimPrefix(remote.command, "sudo ")
			command = strings.ReplaceAll(command, "/etc/systemd/system", dir)
			cmd := exec.Command("bash", "-c", command)
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "TEST_SYSTEMD_DIR="+dir)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			require.NoError(t, err)
			assert.Equal(t, "daemon-reload\nrestart uncloud.service\n", string(calls))
		})
	}
}
