package temporalcli

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/temporalio/cli/internal/printer"
	computepb "go.temporal.io/api/compute/v1"
	deploymentpb "go.temporal.io/api/deployment/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestFormatComputeConfigProto_ScalerBounds(t *testing.T) {
	// Build the scaler details the same way the run methods do.
	scalerDetails, err := gcpCloudRunScalerDetails("gcp-cloud-run", gcpScalerFlags{
		min: 0, minSet: true,
		max: 10, maxSet: true,
		initial: 5, initialSet: true,
		utilization: 0.75, utilizationSet: true,
		scaleDownStabilization: 120 * time.Second, scaleDownStabilizationSet: true,
	})
	require.NoError(t, err)
	require.NotNil(t, scalerDetails)

	cc := &computepb.ComputeConfig{
		ScalingGroups: map[string]*computepb.ComputeConfigScalingGroup{
			"default": {
				Provider: &computepb.ComputeProvider{Type: "gcp-cloud-run"},
				Scaler:   &computepb.ComputeScaler{Type: "rate-based", Details: scalerDetails},
			},
		},
	}

	// JSON/structured path surfaces min, max, initial, utilization, and scale-down-stabilization.
	formatted := formatComputeConfigProto(cc)
	require.NotNil(t, formatted)
	sg, ok := formatted.ScalingGroups["default"]
	require.True(t, ok)
	require.NotNil(t, sg.Scaler)
	require.Equal(t, "rate-based", sg.Scaler.Type)
	require.NotNil(t, sg.Scaler.MinInstances)
	require.NotNil(t, sg.Scaler.MaxInstances)
	require.NotNil(t, sg.Scaler.InitialInstances)
	require.NotNil(t, sg.Scaler.UtilizationTarget)
	require.Equal(t, int64(0), *sg.Scaler.MinInstances)
	require.Equal(t, int64(10), *sg.Scaler.MaxInstances)
	require.Equal(t, int64(5), *sg.Scaler.InitialInstances)
	require.Equal(t, float64(0.75), *sg.Scaler.UtilizationTarget)
	require.Equal(t, "2m 0s", sg.Scaler.ScaleDownStabilization)

	// Human-readable summary reflects the settings (min, initial, max, utilization, scale-down-stabilization).
	require.Equal(t, "gcp-cloud-run (min 0, initial 5, max 10, utilization 0.75, scale-down-stabilization 2m 0s)", computeConfigSummaryStr(cc))

	// Without scaler details, the settings are nil and the summary is just the
	// provider (guards against printing zeroed-out values).
	ccNoBounds := &computepb.ComputeConfig{
		ScalingGroups: map[string]*computepb.ComputeConfigScalingGroup{
			"default": {
				Provider: &computepb.ComputeProvider{Type: "gcp-cloud-run"},
				Scaler:   &computepb.ComputeScaler{Type: "rate-based"},
			},
		},
	}
	formatted = formatComputeConfigProto(ccNoBounds)
	sg = formatted.ScalingGroups["default"]
	require.NotNil(t, sg.Scaler)
	require.Nil(t, sg.Scaler.MinInstances)
	require.Nil(t, sg.Scaler.MaxInstances)
	require.Nil(t, sg.Scaler.InitialInstances)
	require.Nil(t, sg.Scaler.UtilizationTarget)
	require.Empty(t, sg.Scaler.ScaleDownStabilization)
	require.Equal(t, "gcp-cloud-run", computeConfigSummaryStr(ccNoBounds))
}

func TestPrintWorkerDeploymentVersionInfoProto_ServerFields(t *testing.T) {
	ts := func(sec int64) *timestamppb.Timestamp { return timestamppb.New(time.Unix(sec, 0).UTC()) }
	info := &deploymentpb.WorkerDeploymentVersionInfo{
		Status:             enumspb.WORKER_DEPLOYMENT_VERSION_STATUS_DRAINING,
		DeploymentVersion:  &deploymentpb.WorkerDeploymentVersion{DeploymentName: "my-deployment", BuildId: "v1"},
		CreateTime:         ts(1000),
		RoutingChangedTime: ts(3000),
		DrainageInfo: &deploymentpb.VersionDrainageInfo{
			Status:          enumspb.VERSION_DRAINAGE_STATUS_DRAINING,
			LastChangedTime: ts(3000),
			LastCheckedTime: ts(4000),
		},
		LastModifierIdentity: "some-identity",
	}

	t.Run("text", func(t *testing.T) {
		var buf bytes.Buffer
		cctx := &CommandContext{Printer: &printer.Printer{Output: &buf}}
		require.NoError(t, printWorkerDeploymentVersionInfoProto(cctx, info, nil, "Worker Deployment Version:", printVersionInfoOptions{}))
		out := buf.String()
		for _, field := range []string{
			"Status", "RoutingChangedTime",
			"DrainageStatus", "DrainageLastChangedTime", "DrainageLastCheckedTime", "LastModifierIdentity",
		} {
			require.Contains(t, out, field)
		}
		require.Contains(t, out, "draining")
		require.Contains(t, out, "some-identity")
		require.Contains(t, out, time.Unix(3000, 0).UTC().Format(time.RFC3339))
		// Never current or ramping, so these must not be rendered.
		require.NotContains(t, out, "CurrentSinceTime")
		require.NotContains(t, out, "RampingSinceTime")
	})

	t.Run("json", func(t *testing.T) {
		var buf bytes.Buffer
		cctx := &CommandContext{JSONOutput: true, Printer: &printer.Printer{Output: &buf, JSON: true}}
		require.NoError(t, printWorkerDeploymentVersionInfoProto(cctx, info, nil, "", printVersionInfoOptions{}))
		var out formattedWorkerDeploymentVersionInfoType
		require.NoError(t, json.Unmarshal(buf.Bytes(), &out))
		require.Equal(t, "draining", out.Status)
		require.Equal(t, time.Unix(3000, 0).UTC(), *out.RoutingChangedTime)
		require.Equal(t, "some-identity", out.LastModifierIdentity)
		require.NotNil(t, out.DrainageInfo)
		require.Equal(t, "draining", out.DrainageInfo.DrainageStatus)
		require.Equal(t, time.Unix(3000, 0).UTC(), *out.DrainageInfo.LastChangedTime)
		require.Equal(t, time.Unix(4000, 0).UTC(), *out.DrainageInfo.LastCheckedTime)
		require.Nil(t, out.CurrentSinceTime)
		require.Nil(t, out.RampingSinceTime)
	})

	t.Run("json omits unset drainage info", func(t *testing.T) {
		var buf bytes.Buffer
		cctx := &CommandContext{JSONOutput: true, Printer: &printer.Printer{Output: &buf, JSON: true}}
		current := &deploymentpb.WorkerDeploymentVersionInfo{
			Status:             enumspb.WORKER_DEPLOYMENT_VERSION_STATUS_CURRENT,
			DeploymentVersion:  &deploymentpb.WorkerDeploymentVersion{DeploymentName: "my-deployment", BuildId: "v2"},
			CreateTime:         ts(1000),
			RoutingChangedTime: ts(2000),
			CurrentSinceTime:   ts(2000),
		}
		require.NoError(t, printWorkerDeploymentVersionInfoProto(cctx, current, nil, "", printVersionInfoOptions{}))
		var raw map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &raw))
		require.Equal(t, "current", raw["status"])
		require.NotContains(t, raw, "drainageInfo")
	})
}

func TestVersionStatusProtoToStr(t *testing.T) {
	require.Equal(t, "unspecified", versionStatusProtoToStr(enumspb.WORKER_DEPLOYMENT_VERSION_STATUS_UNSPECIFIED))
	require.Equal(t, "inactive", versionStatusProtoToStr(enumspb.WORKER_DEPLOYMENT_VERSION_STATUS_INACTIVE))
	require.Equal(t, "current", versionStatusProtoToStr(enumspb.WORKER_DEPLOYMENT_VERSION_STATUS_CURRENT))
	require.Equal(t, "ramping", versionStatusProtoToStr(enumspb.WORKER_DEPLOYMENT_VERSION_STATUS_RAMPING))
	require.Equal(t, "draining", versionStatusProtoToStr(enumspb.WORKER_DEPLOYMENT_VERSION_STATUS_DRAINING))
	require.Equal(t, "drained", versionStatusProtoToStr(enumspb.WORKER_DEPLOYMENT_VERSION_STATUS_DRAINED))
	require.Equal(t, "created", versionStatusProtoToStr(enumspb.WORKER_DEPLOYMENT_VERSION_STATUS_CREATED))
}
