package devserver

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUIConfig_Distribution(t *testing.T) {
	for _, version := range []string{"1.10.2", "0.0.0-DEV"} {
		t.Run(version, func(t *testing.T) {
			opts := &StartOptions{CLIVersion: version}
			cfg := opts.uiConfig()
			require.Equal(t, "cli", cfg.Distribution)
			require.Equal(t, version, cfg.DistributionVersion)
			// The badge stays off: with it on, ui-server looks up releases on GitHub.
			require.False(t, cfg.NotifyOnNewVersion)
		})
	}
}
