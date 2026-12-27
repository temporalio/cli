package temporalcli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestEnv_Simple(t *testing.T) {
	h := NewCommandHarness(t)
	defer h.Close()

	// Non-existent file, no env found for get
	h.Options.DeprecatedEnvConfig.EnvConfigFile = "does-not-exist"
	res := h.Execute("env", "get", "--env", "myenv1")
	h.ErrorContains(res.Err, `environment "myenv1" not found`)

	// Temp file for env
	tmpFile, err := os.CreateTemp("", "")
	h.NoError(err)
	h.Options.DeprecatedEnvConfig.EnvConfigFile = tmpFile.Name()
	defer os.Remove(h.Options.DeprecatedEnvConfig.EnvConfigFile)

	// Store a key
	res = h.Execute("env", "set", "--env", "myenv1", "-k", "foo", "-v", "bar")
	h.NoError(res.Err)
	// Confirm file is YAML with expected values
	b, err := os.ReadFile(h.Options.DeprecatedEnvConfig.EnvConfigFile)
	h.NoError(err)
	var yamlVals map[string]map[string]map[string]string
	h.NoError(yaml.Unmarshal(b, &yamlVals))
	h.Equal("bar", yamlVals["env"]["myenv1"]["foo"])

	// Store another key and another env
	res = h.Execute("env", "set", "--env", "myenv1", "-k", "baz", "-v", "qux")
	h.NoError(res.Err)
	res = h.Execute("env", "set", "--env", "myenv2", "-k", "foo", "-v", "baz")
	h.NoError(res.Err)

	// Get single prop
	res = h.Execute("env", "get", "--env", "myenv1", "-k", "baz")
	h.NoError(res.Err)
	h.ContainsOnSameLine(res.Stdout.String(), "baz", "qux")
	h.NotContains(res.Stdout.String(), "foo")

	// Get all props for env
	res = h.Execute("env", "get", "--env", "myenv1")
	h.NoError(res.Err)
	h.ContainsOnSameLine(res.Stdout.String(), "foo", "bar")
	h.ContainsOnSameLine(res.Stdout.String(), "baz", "qux")

	// List envs
	res = h.Execute("env", "list")
	h.NoError(res.Err)
	h.Contains(res.Stdout.String(), "myenv1")
	h.Contains(res.Stdout.String(), "myenv2")

	// Delete single env value
	res = h.Execute("env", "delete", "--env", "myenv1", "-k", "foo")
	h.NoError(res.Err)
	res = h.Execute("env", "get", "myenv1")
	h.NoError(res.Err)
	h.NotContains(res.Stdout.String(), "foo")

	// Delete entire env
	res = h.Execute("env", "delete", "myenv2")
	h.NoError(res.Err)
	res = h.Execute("env", "list")
	h.NoError(res.Err)
	h.NotContains(res.Stdout.String(), "myenv2")
}

func TestEnv_InputValidation(t *testing.T) {
	h := NewCommandHarness(t)
	defer h.Close()

	// myenv1 needs to exist
	tmpFile, err := os.CreateTemp("", "")
	h.NoError(err)
	h.Options.DeprecatedEnvConfig.EnvConfigFile = tmpFile.Name()
	defer os.Remove(h.Options.DeprecatedEnvConfig.EnvConfigFile)
	res := h.Execute("env", "set", "--env", "myenv1", "-k", "foo", "-v", "bar")
	h.NoError(res.Err)

	res = h.Execute("env", "get", "--env", "myenv1", "foo.bar")
	h.ErrorContains(res.Err, `cannot specify both`)

	res = h.Execute("env", "get", "-k", "key", "foo.bar")
	h.ErrorContains(res.Err, `cannot specify both`)

	res = h.Execute("env", "get", "--env", "myenv1", "-k", "foo.bar")
	h.ErrorContains(res.Err, `property name may not contain dots`)

	res = h.Execute("env", "set", "--env", "myenv1", "-k", "foo.bar", "-v", "")
	h.ErrorContains(res.Err, `property name may not contain dots`)

	res = h.Execute("env", "set", "--env", "myenv1", "-k", "", "-v", "")
	h.ErrorContains(res.Err, `property name must be specified`)

	res = h.Execute("env", "set", "myenv1")
	h.ErrorContains(res.Err, `property name must be specified`)

	res = h.Execute("env", "set", "myenv1.foo")
	h.ErrorContains(res.Err, `no value provided`)
}

func TestEnv_DeprecationWarningBypassesLogger(t *testing.T) {
	h := NewCommandHarness(t)
	defer h.Close()

	tmpFile, err := os.CreateTemp("", "")
	h.NoError(err)
	h.Options.DeprecatedEnvConfig.EnvConfigFile = tmpFile.Name()
	defer os.Remove(h.Options.DeprecatedEnvConfig.EnvConfigFile)
	res := h.Execute("env", "set", "--env", "myenv1", "-k", "foo", "-v", "bar")
	h.NoError(res.Err)

	// Using deprecated argument syntax should produce a warning on stderr.
	// The warning must bypass the logger so it appears regardless of log level.
	for _, logLevel := range []string{"never", "error", "info"} {
		t.Run("log-level="+logLevel, func(t *testing.T) {
			res = h.Execute("env", "get", "--log-level", logLevel, "myenv1")
			h.NoError(res.Err)

			stderr := res.Stderr.String()
			h.Contains(stderr, "Warning:")
			h.Contains(stderr, "deprecated")

			// Must be a plain-text warning, not a structured log message
			h.False(strings.Contains(stderr, "time="), "warning should not be a structured log message")
			h.False(strings.Contains(stderr, "level="), "warning should not be a structured log message")
		})
	}
}

func TestEnv_FlagsWithEqualsSign(t *testing.T) {
	t.Run("--env overrides TEMPORAL_ENV", func(t *testing.T) {
		h, envFile := createEnvTestContext(t)
		h.Options.DeprecatedEnvConfig.EnvConfigFile = envFile
		h.Options.EnvLookup = EnvLookupMap{"TEMPORAL_ENV": "staging"}

		// JSON output shows that the settings of prod were applied
		res := h.Execute("env", "get", "--env=prod", "-k", "output")

		h.NoError(res.Err)
		h.JSONEq(`[{"property": "output", "value": "json"}]`, res.Stdout.String())
	})

	t.Run("--env fails for an unknown environment", func(t *testing.T) {
		h, envFile := createEnvTestContext(t)
		h.Options.DeprecatedEnvConfig.EnvConfigFile = envFile

		res := h.Execute("env", "get", "--env=missing")

		h.ErrorContains(res.Err, `environment "missing" not found`)
	})

	t.Run("--env-file selects the file", func(t *testing.T) {
		h, envFile := createEnvTestContext(t)

		res := h.Execute("env", "list", "--env-file="+envFile)

		h.NoError(res.Err)
		h.Contains(res.Stdout.String(), "prod")
		h.Contains(res.Stdout.String(), "staging")
	})
}

func TestEnv_FlagValueThatLooksLikeEnvFile(t *testing.T) {
	h, envFile := createEnvTestContext(t)
	otherFile := filepath.Join(t.TempDir(), "other.yaml")

	res := h.Execute("env", "set", "--env-file", envFile, "--env", "prod",
		"-k", "tag", "--value", "--env-file="+otherFile)

	h.NoError(res.Err)
	h.NoFileExists(otherFile)
	b, err := os.ReadFile(envFile)
	h.NoError(err)
	h.Contains(string(b), "tag: --env-file="+otherFile)
}

func TestEnv_CompletesPartialEnvName(t *testing.T) {
	for _, args := range [][]string{{"--env", "p"}, {"--env=p"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h, envFile := createEnvTestContext(t)
			h.Options.DeprecatedEnvConfig.EnvConfigFile = envFile

			res := h.Execute(append([]string{"__complete", "env", "get"}, args...)...)

			h.NoError(res.Err)
			h.Contains(res.Stdout.String(), ":0")
		})
	}
}

// Cobra parses the flags of the completed command after the env file would be
// read, so completion must not depend on the default environment or file.
func TestEnv_CompletionIgnoresDefaults(t *testing.T) {
	t.Run("missing TEMPORAL_ENV", func(t *testing.T) {
		h, envFile := createEnvTestContext(t)
		h.Options.DeprecatedEnvConfig.EnvConfigFile = envFile
		h.Options.EnvLookup = EnvLookupMap{"TEMPORAL_ENV": "missing"}

		res := h.Execute("__complete", "env", "get", "--env", "prod", "--ke")

		h.NoError(res.Err)
		h.Contains(res.Stdout.String(), "--key")
	})

	t.Run("invalid default file", func(t *testing.T) {
		h, envFile := createEnvTestContext(t)
		defaultFile := filepath.Join(os.Getenv("HOME"), ".config", "temporalio", "temporal.yaml")
		h.NoError(os.MkdirAll(filepath.Dir(defaultFile), 0o700))
		h.NoError(os.WriteFile(defaultFile, []byte("KEY=value\n"), 0o600))

		res := h.Execute("__complete", "env", "get", "--env-file", envFile, "--ke")

		h.NoError(res.Err)
		h.Contains(res.Stdout.String(), "--key")
	})
}

// createEnvTestContext writes an env file with two environments. The home
// directory is empty, so the default env file does not exist.
func createEnvTestContext(t *testing.T) (h *CommandHarness, envFile string) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	h = NewCommandHarness(t)
	h.Options.EnvLookup = EnvLookupMap{}
	envFile = filepath.Join(t.TempDir(), "temporal.yaml")
	h.NoError(os.WriteFile(envFile, []byte(`env:
  prod:
    output: json
  staging:
    output: text
`), 0o600))
	return h, envFile
}
