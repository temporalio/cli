package temporalcli

import (
	"fmt"
	"slices"

	commonpb "go.temporal.io/api/common/v1"
	computepb "go.temporal.io/api/compute/v1"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

func (c *TemporalWorkerDeploymentVersionComputeConfigGcpCloudRunCreateCommand) run(cctx *CommandContext, args []string) error {
	provider, err := gcpCloudRunProvider(c.Project, c.WorkerPoolRegion, c.WorkerPool, c.ServiceAccount)
	if err != nil {
		return err
	}
	scalerDetails, err := c.RateBasedScalerOptions.details()
	if err != nil {
		return err
	}
	sg, err := c.ScalingGroupOptions.scalingGroup()
	if err != nil {
		return err
	}
	sg.Provider = provider
	sg.Scaler = &computepb.ComputeScaler{Type: rateBasedScalerType, Details: scalerDetails}
	return createVersionWithScalingGroup(cctx, c.Parent.Parent.Parent.Parent.Parent, c.deploymentVersion(), c.ScalingGroup, sg, gcpCloudRunProviderType)
}

func (c *TemporalWorkerDeploymentVersionComputeConfigGcpCloudRunUpdateCommand) run(cctx *CommandContext, args []string) error {
	provider, err := c.provider()
	if err != nil {
		return err
	}
	scalerDetails, err := c.RateBasedScalerOptions.details()
	if err != nil {
		return err
	}
	sg, paths, err := c.ScalingGroupOptions.update()
	if err != nil {
		return err
	}
	switch {
	case provider != nil:
		// Provider (re)configuration: rebuild the provider and scaler type,
		// and reset scaler.details to the scaler flags that are passed (none
		// means the server defaults).
		sg.Provider = provider
		sg.Scaler = &computepb.ComputeScaler{Type: rateBasedScalerType, Details: scalerDetails}
		paths = append(paths, "provider.type", "provider.details", "scaler.type", "scaler.details")
	case scalerDetails != nil:
		// Scaler-only update: change scaler.details without touching the
		// provider or scaler type.
		sg.Scaler = &computepb.ComputeScaler{Details: scalerDetails}
		paths = append(paths, "scaler.details")
	}
	if len(paths) == 0 {
		return fmt.Errorf("no compute configuration provided to update")
	}
	update := &computepb.ComputeConfigScalingGroupUpdate{
		ScalingGroup: sg,
		UpdateMask:   &fieldmaskpb.FieldMask{Paths: paths},
	}
	return updateVersionScalingGroup(cctx, c.Parent.Parent.Parent.Parent.Parent, c.deploymentVersion(), c.ScalingGroup, update, gcpCloudRunProviderType)
}

// provider returns the GCP Cloud Run provider to set, or nil to leave it
// unchanged. The provider flags are all or nothing, because the provider's
// details are replaced as a whole.
func (c *TemporalWorkerDeploymentVersionComputeConfigGcpCloudRunUpdateCommand) provider() (*computepb.ComputeProvider, error) {
	flags := []string{"project", "worker-pool-region", "worker-pool", "service-account"}
	if !slices.ContainsFunc(flags, c.Command.Flags().Changed) {
		return nil, nil
	}
	for _, flag := range flags {
		if !c.Command.Flags().Changed(flag) {
			return nil, fmt.Errorf("--%s is required when changing the provider", flag)
		}
	}
	return gcpCloudRunProvider(c.Project, c.WorkerPoolRegion, c.WorkerPool, c.ServiceAccount)
}

// The GCP Cloud Run compute provider.
const gcpCloudRunProviderType = "gcp-cloud-run"

// gcpCloudRunProvider builds the GCP Cloud Run compute provider from the
// provider flags. Provider config keys:
// https://github.com/temporalio/temporal-auto-scaled-workers/blob/main/wci/workflow/compute_provider/gcp_cloudrun.go
func gcpCloudRunProvider(project, region, workerPool, serviceAccount string) (*computepb.ComputeProvider, error) {
	if project == "" {
		return nil, fmt.Errorf("--project cannot be empty")
	}
	if region == "" {
		return nil, fmt.Errorf("--worker-pool-region cannot be empty")
	}
	if workerPool == "" {
		return nil, fmt.Errorf("--worker-pool cannot be empty")
	}
	if serviceAccount == "" {
		return nil, fmt.Errorf("--service-account cannot be empty")
	}
	payload, err := converter.GetDefaultDataConverter().ToPayload(map[string]any{
		"project":         project,
		"region":          region,
		"worker_pool":     workerPool,
		"service_account": serviceAccount,
	})
	if err != nil {
		return nil, err
	}
	return &computepb.ComputeProvider{Type: gcpCloudRunProviderType, Details: payload}, nil
}

// details builds the details of the worker controller's rate-based scaler, used
// by compute providers that size a set of Workers, such as GCP Cloud Run, from
// the scaler flags that are set. Each flag that is not set keeps the server
// default. The server checks the settings against each other and against its
// defaults for the flags that are not set. Config keys:
// https://github.com/temporalio/temporal-auto-scaled-workers/blob/main/wci/workflow/scaling_algorithm/rate_based.go
func (o *RateBasedScalerOptions) details() (*commonpb.Payload, error) {
	set := o.FlagSet.Changed
	details := map[string]any{}
	if set("min-instances") {
		if o.MinInstances < 0 {
			return nil, fmt.Errorf("--min-instances cannot be negative")
		}
		details[scalerKeyMinCount] = o.MinInstances
	}
	if set("max-instances") {
		if o.MaxInstances < 1 {
			return nil, fmt.Errorf("--max-instances must be at least 1")
		}
		details[scalerKeyMaxCount] = o.MaxInstances
	}
	if set("initial-instances") {
		details[scalerKeyInitialCount] = o.InitialInstances
	}
	if set("utilization-target") {
		// The (0, 1] range is intrinsic to utilization_target's meaning, not a
		// default that could drift, so mirroring the check here is safe.
		if o.UtilizationTarget <= 0 || o.UtilizationTarget > 1 {
			return nil, fmt.Errorf("--utilization-target must be greater than 0 and at most 1")
		}
		details[scalerKeyUtilizationTarget] = o.UtilizationTarget
	}
	if set("scale-down-stabilization-ms") {
		if o.ScaleDownStabilizationMs < 0 {
			return nil, fmt.Errorf("--scale-down-stabilization-ms cannot be negative")
		}
		details[scalerKeyNoSyncQuietMs] = o.ScaleDownStabilizationMs
	}
	if set("scale-up-cooldown-ms") {
		if o.ScaleUpCooldownMs < 0 {
			return nil, fmt.Errorf("--scale-up-cooldown-ms cannot be negative")
		}
		details["scale_up_cooldown_ms"] = o.ScaleUpCooldownMs
	}
	if set("scale-down-cooldown-ms") {
		if o.ScaleDownCooldownMs < 0 {
			return nil, fmt.Errorf("--scale-down-cooldown-ms cannot be negative")
		}
		details["scale_down_cooldown_ms"] = o.ScaleDownCooldownMs
	}
	if set("metrics-poll-interval-ms") {
		if o.MetricsPollIntervalMs < 0 {
			return nil, fmt.Errorf("--metrics-poll-interval-ms cannot be negative")
		}
		details["metrics_poll_interval_ms"] = o.MetricsPollIntervalMs
	}
	if set("min-instances") && set("max-instances") && o.MinInstances > o.MaxInstances {
		return nil, fmt.Errorf("--min-instances cannot exceed --max-instances")
	}
	if set("initial-instances") && set("min-instances") && set("max-instances") && (o.InitialInstances < o.MinInstances || o.InitialInstances > o.MaxInstances) {
		return nil, fmt.Errorf("--initial-instances must be between --min-instances and --max-instances")
	}
	if set("metrics-poll-interval-ms") && set("scale-up-cooldown-ms") && o.ScaleUpCooldownMs > o.MetricsPollIntervalMs {
		return nil, fmt.Errorf("--scale-up-cooldown-ms cannot exceed --metrics-poll-interval-ms")
	}
	if set("metrics-poll-interval-ms") && set("scale-down-cooldown-ms") && o.ScaleDownCooldownMs > o.MetricsPollIntervalMs {
		return nil, fmt.Errorf("--scale-down-cooldown-ms cannot exceed --metrics-poll-interval-ms")
	}
	if len(details) == 0 {
		return nil, nil
	}
	return converter.GetDefaultDataConverter().ToPayload(details)
}
