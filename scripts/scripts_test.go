package scripts

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstallPublicIPDiscoveryBeforeStart(t *testing.T) {
	// Load the installer's functions without running installation or touching the host.
	functions, _, found := strings.Cut(InstallScript, `log "⏳ Running Uncloud install script..."`)
	require.True(t, found)
	cmd := exec.Command("bash", "-c", functions+`
set -eu
log() { :; }
systemctl() {
    if [[ "$1" == "restart" ]]; then
        if [[ "$expect_disabled" == "true" ]]; then
            test "$(cat "${INSTALL_SYSTEMD_DIR}/uncloud.service.d/public-ip-discovery.conf")" = $'[Service]\nEnvironment=UNCLOUD_NO_PUBLIC_IP_DISCOVERY=true'
        else
            test ! -e "${INSTALL_SYSTEMD_DIR}/uncloud.service.d/public-ip-discovery.conf"
        fi
    fi
}
INSTALL_SYSTEMD_DIR="$1"
INSTALL_ONLY=false
UNCLOUD_NO_PUBLIC_IP_DISCOVERY=false
expect_disabled=false
install_uncloud_systemd
start_uncloud
UNCLOUD_NO_PUBLIC_IP_DISCOVERY=true
expect_disabled=true
install_uncloud_systemd
start_uncloud
# An upgrade without the option must preserve the saved setting.
UNCLOUD_NO_PUBLIC_IP_DISCOVERY=false
install_uncloud_systemd
start_uncloud
`, "test-installer", t.TempDir())
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
}
