package temporalcli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOmitHeaders(t *testing.T) {
	h := NewCommandHarness(t)
	defer h.Close()
	config := filepath.Join(t.TempDir(), "env.yaml")
	require.NoError(t, os.WriteFile(config, []byte("env:\n  example:\n    namespace: demo\n"), 0600))
	h.Options.DeprecatedEnvConfig.EnvConfigFile = config

	withHeader := h.Execute("env", "list", "--color", "never")
	require.NoError(t, withHeader.Err)
	header, rows, _ := strings.Cut(withHeader.Stdout.String(), "\n")
	require.Contains(t, header, "Name")
	require.Contains(t, rows, "example")

	withoutHeader := h.Execute("env", "list", "--color", "never", "--omit-headers")
	require.NoError(t, withoutHeader.Err)
	require.Equal(t, rows, withoutHeader.Stdout.String())

	for _, format := range []string{"json", "jsonl"} {
		t.Run(format, func(t *testing.T) {
			defaultOutput := h.Execute("env", "list", "--output", format)
			require.NoError(t, defaultOutput.Err)
			require.Contains(t, defaultOutput.Stdout.String(), "example")
			omitted := h.Execute("env", "list", "--output", format, "--omit-headers")
			require.NoError(t, omitted.Err)
			require.Equal(t, defaultOutput.Stdout.String(), omitted.Stdout.String())
		})
	}
}
