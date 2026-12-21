package temporalcli

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/google/uuid"
	"github.com/temporalio/cli/internal/printer"
	commonpb "go.temporal.io/api/common/v1"
	computepb "go.temporal.io/api/compute/v1"
	deploymentpb "go.temporal.io/api/deployment/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func describeVersionComputeConfig(
	cctx *CommandContext,
	cl workflowservice.WorkflowServiceClient,
	namespace string,
	version *deploymentpb.WorkerDeploymentVersion,
) (*computepb.ComputeConfig, error) {
	resp, err := cl.DescribeWorkerDeploymentVersion(cctx, &workflowservice.DescribeWorkerDeploymentVersionRequest{
		Namespace:         namespace,
		DeploymentVersion: version,
	})
	if err != nil {
		return nil, fmt.Errorf("error describing worker deployment version: %w", err)
	}
	return resp.GetWorkerDeploymentVersionInfo().GetComputeConfig(), nil
}

func (o *DeploymentVersionOptions) deploymentVersion() *deploymentpb.WorkerDeploymentVersion {
	return &deploymentpb.WorkerDeploymentVersion{
		DeploymentName: o.DeploymentName,
		BuildId:        o.BuildId,
	}
}

func (c *TemporalWorkerDeploymentVersionCreateCommand) run(cctx *CommandContext, args []string) error {
	worker := c.Parent.Parent.Parent
	cl, err := dialClient(cctx, &worker.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	_, err = cl.WorkflowService().CreateWorkerDeploymentVersion(cctx, &workflowservice.CreateWorkerDeploymentVersionRequest{
		Namespace:         worker.Namespace,
		DeploymentVersion: c.deploymentVersion(),
		Identity:          worker.Identity,
		RequestId:         uuid.NewString(),
	})
	if err != nil {
		return fmt.Errorf("error creating worker deployment version: %w", err)
	}
	cctx.Printer.Println("Successfully created worker deployment version")
	return nil
}

func (c *TemporalWorkerDeploymentVersionDescribeCommand) run(cctx *CommandContext, args []string) error {
	worker := c.Parent.Parent.Parent
	cl, err := dialClient(cctx, &worker.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	// Use raw gRPC instead of SDK's DeploymentClient to avoid circular dependency
	// with SDK release that exposes TaskQueuesInfos in DescribeVersionResponse
	resp, err := cl.WorkflowService().DescribeWorkerDeploymentVersion(cctx, &workflowservice.DescribeWorkerDeploymentVersionRequest{
		Namespace:            worker.Namespace,
		DeploymentVersion:    c.deploymentVersion(),
		ReportTaskQueueStats: c.ReportTaskQueueStats,
	})
	if err != nil {
		return fmt.Errorf("error describing worker deployment version: %w", err)
	}
	return printWorkerDeploymentVersionInfoProto(cctx, resp.GetWorkerDeploymentVersionInfo(), resp.GetVersionTaskQueues(), "Worker Deployment Version:", printVersionInfoOptions{
		showStats: c.ReportTaskQueueStats,
	})
}

func (c *TemporalWorkerDeploymentVersionComputeConfigDescribeCommand) run(cctx *CommandContext, args []string) error {
	worker := c.Parent.Parent.Parent.Parent
	cl, err := dialClient(cctx, &worker.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	cc, err := describeVersionComputeConfig(cctx, cl.WorkflowService(), worker.Namespace, c.deploymentVersion())
	if err != nil {
		return err
	}
	described := formatComputeConfigDescription(cc)
	if cctx.JSONOutput {
		return cctx.Printer.PrintStructured(described, printer.StructuredOptions{})
	}
	if len(described.ScalingGroups) == 0 {
		cctx.Printer.Println("Worker deployment version has no compute config")
		return nil
	}

	type scalingGroupCard struct {
		ScalingGroup string
		RegionId     string `cli:",cardOmitEmpty"`
		Provider     string `cli:",cardOmitEmpty"`
		Scaler       string `cli:",cardOmitEmpty"`
	}
	keys := slices.Sorted(maps.Keys(described.ScalingGroups))
	cards := make([]scalingGroupCard, 0, len(keys))
	for _, key := range keys {
		sg := described.ScalingGroups[key]
		card := scalingGroupCard{ScalingGroup: key, RegionId: sg.RegionId}
		if sg.Provider != nil {
			card.Provider = sg.Provider.summary()
		}
		if sg.Scaler != nil {
			card.Scaler = scalerSummary(sg.Scaler)
		}
		cards = append(cards, card)
	}
	cctx.Printer.Println(color.MagentaString("Compute Config Scaling Groups:"))
	return cctx.Printer.PrintStructured(cards, printer.StructuredOptions{})
}

func (c *TemporalWorkerDeploymentVersionDeleteCommand) run(cctx *CommandContext, args []string) error {
	worker := c.Parent.Parent.Parent
	cl, err := dialClient(cctx, &worker.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	dHandle := cl.WorkerDeploymentClient().GetHandle(c.DeploymentName)
	_, err = dHandle.DeleteVersion(cctx, client.WorkerDeploymentDeleteVersionOptions{
		BuildID:      c.BuildId,
		SkipDrainage: c.SkipDrainage,
		Identity:     worker.Identity,
	})
	if err != nil {
		return fmt.Errorf("error deleting worker deployment version: %w", err)
	}

	cctx.Printer.Println("Successfully deleted worker deployment version")
	return nil
}

func (c *TemporalWorkerDeploymentVersionComputeConfigRemoveCommand) run(cctx *CommandContext, args []string) error {
	removeOne := c.Command.Flags().Changed("scaling-group")
	if removeOne && c.ScalingGroup == "" {
		return fmt.Errorf("--scaling-group cannot be empty")
	}
	if removeOne && c.Yes {
		return fmt.Errorf("--yes cannot be used with --scaling-group")
	}

	worker := c.Parent.Parent.Parent.Parent
	cl, err := dialClient(cctx, &worker.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	// The scaling groups are read first because the API removes them by key and
	// silently ignores keys that do not exist.
	cc, err := describeVersionComputeConfig(cctx, cl.WorkflowService(), worker.Namespace, c.deploymentVersion())
	if err != nil {
		return err
	}
	var keys []string
	if removeOne {
		if _, ok := cc.GetScalingGroups()[c.ScalingGroup]; !ok {
			return fmt.Errorf("scaling group %q not found; run `temporal worker deployment version compute-config describe` to see the scaling groups of this worker deployment version", c.ScalingGroup)
		}
		keys = []string{c.ScalingGroup}
	} else {
		keys = slices.Sorted(maps.Keys(cc.GetScalingGroups()))
		if len(keys) == 0 {
			cctx.Printer.Println("Worker deployment version has no compute config to remove")
			return nil
		}
		prompt := fmt.Sprintf("Remove all %d scaling groups (%s) from Worker Deployment Version %q with Build ID %q? y/N",
			len(keys), strings.Join(keys, ", "), c.DeploymentName, c.BuildId)
		if len(keys) == 1 {
			prompt = fmt.Sprintf("Remove scaling group %q from Worker Deployment Version %q with Build ID %q? y/N",
				keys[0], c.DeploymentName, c.BuildId)
		}
		yes, err := cctx.promptYes(prompt, c.Yes)
		if err != nil {
			return err
		} else if !yes {
			return fmt.Errorf("user denied confirmation")
		}
	}
	_, err = cl.WorkflowService().UpdateWorkerDeploymentVersionComputeConfig(cctx, &workflowservice.UpdateWorkerDeploymentVersionComputeConfigRequest{
		Namespace:                        worker.Namespace,
		DeploymentVersion:                c.deploymentVersion(),
		RemoveComputeConfigScalingGroups: keys,
		Identity:                         worker.Identity,
		RequestId:                        uuid.NewString(),
	})
	if err != nil {
		return fmt.Errorf("error removing worker deployment version compute config: %w", err)
	}
	cctx.Printer.Println("Successfully removed worker deployment version compute config")
	return nil
}

// scalingGroup builds the provider-independent part of a scaling group from
// the --scaling-group and --region-id flags. Scaling groups set from the CLI
// serve every Task Queue type.
func (o *ScalingGroupOptions) scalingGroup() (*computepb.ComputeConfigScalingGroup, error) {
	if o.ScalingGroup == "" {
		return nil, fmt.Errorf("--scaling-group cannot be empty")
	}
	sg := &computepb.ComputeConfigScalingGroup{}
	if o.FlagSet.Changed("region-id") {
		if o.RegionId == "" {
			return nil, fmt.Errorf("--region-id cannot be empty")
		}
		sg.RegionIds = []string{o.RegionId}
	}
	return sg, nil
}

// update builds the provider-independent part of a scaling group update: the
// fields whose flags are passed, and their update mask paths.
func (o *ScalingGroupOptions) update() (*computepb.ComputeConfigScalingGroup, []string, error) {
	sg, err := o.scalingGroup()
	if err != nil {
		return nil, nil, err
	}
	var paths []string
	if o.FlagSet.Changed("region-id") {
		paths = append(paths, "region_ids")
	}
	return sg, paths, nil
}

// createVersionWithScalingGroup creates a Worker Deployment Version with one
// scaling group. provider is the compute-config subcommand of the scaling
// group's compute provider, used in the error hint.
func createVersionWithScalingGroup(
	cctx *CommandContext,
	worker *TemporalWorkerCommand,
	version *deploymentpb.WorkerDeploymentVersion,
	key string,
	sg *computepb.ComputeConfigScalingGroup,
	provider string,
) error {
	cl, err := dialClient(cctx, &worker.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	_, err = cl.WorkflowService().CreateWorkerDeploymentVersion(cctx, &workflowservice.CreateWorkerDeploymentVersionRequest{
		Namespace:         worker.Namespace,
		DeploymentVersion: version,
		ComputeConfig: &computepb.ComputeConfig{
			ScalingGroups: map[string]*computepb.ComputeConfigScalingGroup{key: sg},
		},
		Identity:  worker.Identity,
		RequestId: uuid.NewString(),
	})
	var alreadyExists *serviceerror.AlreadyExists
	if errors.As(err, &alreadyExists) {
		return fmt.Errorf("error creating worker deployment version: %w; to set its compute config, use `temporal worker deployment version compute-config %s update`", err, provider)
	}
	if err != nil {
		return fmt.Errorf("error creating worker deployment version: %w", err)
	}
	cctx.Printer.Println("Successfully created worker deployment version")
	return nil
}

// updateVersionScalingGroup updates one scaling group of an existing Worker
// Deployment Version. provider is the compute-config subcommand of the scaling
// group's compute provider, used in the error hint.
func updateVersionScalingGroup(
	cctx *CommandContext,
	worker *TemporalWorkerCommand,
	version *deploymentpb.WorkerDeploymentVersion,
	key string,
	update *computepb.ComputeConfigScalingGroupUpdate,
	provider string,
) error {
	cl, err := dialClient(cctx, &worker.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	_, err = cl.WorkflowService().UpdateWorkerDeploymentVersionComputeConfig(cctx, &workflowservice.UpdateWorkerDeploymentVersionComputeConfigRequest{
		Namespace:         worker.Namespace,
		DeploymentVersion: version,
		ComputeConfigScalingGroups: map[string]*computepb.ComputeConfigScalingGroupUpdate{
			key: update,
		},
		Identity:  worker.Identity,
		RequestId: uuid.NewString(),
	})
	var notFound *serviceerror.NotFound
	if errors.As(err, &notFound) {
		return fmt.Errorf("error updating worker deployment version compute config: %w; to create it, use `temporal worker deployment version compute-config %s create`", err, provider)
	}
	if err != nil {
		return fmt.Errorf("error updating worker deployment version compute config: %w", err)
	}
	cctx.Printer.Println("Successfully updated worker deployment version compute config")
	return nil
}

// passed reports whether any of the role flags is passed.
func (o *AwsAssumeRoleOptions) passed() bool {
	return slices.ContainsFunc([]string{"assume-role-arn", "assume-role-external-id", "skip-role-and-external-id"}, o.FlagSet.Changed)
}

// The worker controller's no-sync scaler, which starts Workers by invoking them,
// such as AWS Lambda functions.
const noSyncScalerType = "no-sync"

// noSyncScalingGroup builds a scaling group for a compute provider that uses the
// no-sync scaler.
func noSyncScalingGroup(
	group *ScalingGroupOptions,
	provider *computepb.ComputeProvider,
	scalerDetails *commonpb.Payload,
) (*computepb.ComputeConfigScalingGroup, error) {
	sg, err := group.scalingGroup()
	if err != nil {
		return nil, err
	}
	sg.Provider = provider
	sg.Scaler = &computepb.ComputeScaler{Type: noSyncScalerType, Details: scalerDetails}
	return sg, nil
}

// noSyncScalingGroupUpdate builds an update of a scaling group for a compute
// provider that uses the no-sync scaler, from the flags that are passed. The
// provider is nil when its flags are not passed.
func noSyncScalingGroupUpdate(
	group *ScalingGroupOptions,
	provider *computepb.ComputeProvider,
	scalerDetails *commonpb.Payload,
) (*computepb.ComputeConfigScalingGroupUpdate, error) {
	sg, paths, err := group.update()
	if err != nil {
		return nil, err
	}
	switch {
	case provider != nil:
		// Provider (re)configuration: rebuild the provider and scaler type,
		// and keep scaler.details consistent with the (possibly new) type.
		sg.Provider = provider
		sg.Scaler = &computepb.ComputeScaler{Type: noSyncScalerType, Details: scalerDetails}
		paths = append(paths, "provider.type", "provider.details", "scaler.type", "scaler.details")
	case scalerDetails != nil:
		// Scaler-only update: change scaler.details without touching the
		// provider or scaler type.
		sg.Scaler = &computepb.ComputeScaler{Details: scalerDetails}
		paths = append(paths, "scaler.details")
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no compute configuration provided to update")
	}
	return &computepb.ComputeConfigScalingGroupUpdate{
		ScalingGroup: sg,
		UpdateMask:   &fieldmaskpb.FieldMask{Paths: paths},
	}, nil
}

// setDetails sets the role that the server assumes in an AWS compute provider's
// details. The AWS compute providers read it from the same config keys.
func (o *AwsAssumeRoleOptions) setDetails(details map[string]any) error {
	if o.SkipRoleAndExternalId {
		if o.AssumeRoleArn != "" || o.AssumeRoleExternalId != "" {
			return fmt.Errorf("--assume-role-arn and --assume-role-external-id must be omitted when --skip-role-and-external-id is passed")
		}
		return nil
	}
	if o.AssumeRoleArn == "" || o.AssumeRoleExternalId == "" {
		return fmt.Errorf("--assume-role-arn and --assume-role-external-id are required unless --skip-role-and-external-id is passed")
	}
	details["role"] = o.AssumeRoleArn
	details["role_external_id"] = o.AssumeRoleExternalId
	return nil
}

// details builds the details of the worker controller's no-sync scaler, used by
// compute providers that start Workers by invoking them, such as AWS Lambda,
// from the scaling flags that are set. Each flag is named after the config key
// it sets, with dashes for underscores. It returns nil when none are set, so the
// server defaults apply. The settings are validated by the server. Config keys:
// https://github.com/temporalio/temporal-auto-scaled-workers/blob/main/wci/workflow/scaling_algorithm/no_sync_match.go
func (o *NoSyncScalerOptions) details() (*commonpb.Payload, error) {
	details := o.detailsMap()
	if len(details) == 0 {
		return nil, nil
	}
	return converter.GetDefaultDataConverter().ToPayload(details)
}

// detailsMap returns the no-sync scaler config keys set by the flags that are
// passed.
func (o *NoSyncScalerOptions) detailsMap() map[string]any {
	details := map[string]any{}
	for flag, value := range map[string]any{
		"scale-up-backlog-threshold":                o.ScaleUpBacklogThreshold,
		"scale-up-cooloff-ms":                       o.ScaleUpCooloffMs,
		"max-worker-lifetime-ms":                    o.MaxWorkerLifetimeMs,
		"metrics-poll-interval-ms":                  o.MetricsPollIntervalMs,
		"scale-up-dispatch-rate-epsilon":            o.ScaleUpDispatchRateEpsilon,
		"scale-up-dispatch-rate-epsilon-confirm-ms": o.ScaleUpDispatchRateEpsilonConfirmMs,
		"suppress-scale-up-ms":                      o.SuppressScaleUpMs,
		"suppress-poll-interval-ms":                 o.SuppressPollIntervalMs,
	} {
		if o.FlagSet.Changed(flag) {
			details[strings.ReplaceAll(flag, "-", "_")] = value
		}
	}
	return details
}

type formattedComputeConfigDescription struct {
	ScalingGroups map[string]formattedScalingGroupDescription `json:"scalingGroups"`
}

type formattedScalingGroupDescription struct {
	RegionId string                        `json:"regionId,omitempty"`
	Provider *formattedProviderDescription `json:"provider,omitempty"`
	Scaler   *formattedScalerDescription   `json:"scaler,omitempty"`
}

type formattedProviderDescription struct {
	Type             string `json:"type"`
	FunctionArn      string `json:"functionArn,omitempty"`
	AssumeRoleArn    string `json:"assumeRoleArn,omitempty"`
	EndpointArn      string `json:"endpointArn,omitempty"`
	Project          string `json:"project,omitempty"`
	WorkerPoolRegion string `json:"workerPoolRegion,omitempty"`
	WorkerPool       string `json:"workerPool,omitempty"`
	ServiceAccount   string `json:"serviceAccount,omitempty"`
	AppName          string `json:"appName,omitempty"`
	FunctionName     string `json:"functionName,omitempty"`
	Environment      string `json:"environment,omitempty"`
	WorkspaceID      string `json:"workspaceId,omitempty"`
	AppVersion       string `json:"appVersion,omitempty"`
}

func formatProviderDescription(p *computepb.ComputeProvider) *formattedProviderDescription {
	desc := &formattedProviderDescription{Type: p.GetType()}
	if p.GetDetails() == nil {
		return desc
	}
	var payload map[string]any
	if err := converter.GetDefaultDataConverter().FromPayload(p.GetDetails(), &payload); err != nil {
		return desc
	}
	// Expose the configured resource identifiers. AWS external IDs are used for authentication.
	switch desc.Type {
	case awsLambdaProviderType:
		desc.FunctionArn, _ = payload["arn"].(string)
		desc.AssumeRoleArn, _ = payload["role"].(string)
	case awsAgentcoreProviderType:
		desc.EndpointArn, _ = payload["endpoint_arn"].(string)
		desc.AssumeRoleArn, _ = payload["role"].(string)
	case gcpCloudRunProviderType:
		desc.Project, _ = payload["project"].(string)
		desc.WorkerPoolRegion, _ = payload["region"].(string)
		desc.WorkerPool, _ = payload["worker_pool"].(string)
		desc.ServiceAccount, _ = payload["service_account"].(string)
	case modalProviderType:
		desc.AppName, _ = payload["app_name"].(string)
		desc.FunctionName, _ = payload["function_name"].(string)
		desc.Environment, _ = payload["environment"].(string)
		desc.WorkspaceID, _ = payload["workspace_id"].(string)
		desc.AppVersion, _ = payload["version"].(string)
	}
	return desc
}

// summary returns a provider's type followed by the details that are set, such
// as "aws-lambda (function_arn=arn:aws:lambda:..., assume_role_arn=arn:aws:iam::...)".
func (p *formattedProviderDescription) summary() string {
	var parts []string
	add := func(key, value string) {
		if value != "" {
			parts = append(parts, key+"="+value)
		}
	}
	add("function_arn", p.FunctionArn)
	add("endpoint_arn", p.EndpointArn)
	add("assume_role_arn", p.AssumeRoleArn)
	add("project", p.Project)
	add("worker_pool_region", p.WorkerPoolRegion)
	add("worker_pool", p.WorkerPool)
	add("service_account", p.ServiceAccount)
	add("app_name", p.AppName)
	add("function_name", p.FunctionName)
	add("environment", p.Environment)
	add("workspace_id", p.WorkspaceID)
	add("app_version", p.AppVersion)
	if len(parts) == 0 {
		return p.Type
	}
	return p.Type + " (" + strings.Join(parts, ", ") + ")"
}

type formattedScalerDescription struct {
	Type                                string   `json:"type"`
	ScaleUpBacklogThreshold             *int64   `json:"scaleUpBacklogThreshold,omitempty"`
	ScaleUpCooloffMs                    *int64   `json:"scaleUpCooloffMs,omitempty"`
	MaxWorkerLifetimeMs                 *int64   `json:"maxWorkerLifetimeMs,omitempty"`
	MetricsPollIntervalMs               *int64   `json:"metricsPollIntervalMs,omitempty"`
	ScaleUpDispatchRateEpsilon          *float64 `json:"scaleUpDispatchRateEpsilon,omitempty"`
	ScaleUpDispatchRateEpsilonConfirmMs *int64   `json:"scaleUpDispatchRateEpsilonConfirmMs,omitempty"`
	SuppressScaleUpMs                   *int64   `json:"suppressScaleUpMs,omitempty"`
	SuppressPollIntervalMs              *int64   `json:"suppressPollIntervalMs,omitempty"`
	MinInstances                        *int64   `json:"minInstances,omitempty"`
	MaxInstances                        *int64   `json:"maxInstances,omitempty"`
	InitialInstances                    *int64   `json:"initialInstances,omitempty"`
	UtilizationTarget                   *float64 `json:"utilizationTarget,omitempty"`
	ScaleDownStabilizationMs            *int64   `json:"scaleDownStabilizationMs,omitempty"`
	ScaleUpCooldownMs                   *int64   `json:"scaleUpCooldownMs,omitempty"`
	ScaleDownCooldownMs                 *int64   `json:"scaleDownCooldownMs,omitempty"`
	InvokePerTask                       *bool    `json:"invokePerTask,omitempty"`
}

func formatComputeConfigDescription(cc *computepb.ComputeConfig) formattedComputeConfigDescription {
	out := formattedComputeConfigDescription{ScalingGroups: map[string]formattedScalingGroupDescription{}}
	for name, msgSG := range cc.GetScalingGroups() {
		// The CLI sets one region; a scaling group set through the API may have
		// several, which are shown together.
		sg := formattedScalingGroupDescription{RegionId: strings.Join(msgSG.GetRegionIds(), ", ")}
		if p := msgSG.GetProvider(); p != nil {
			sg.Provider = formatProviderDescription(p)
		}
		if s := msgSG.GetScaler(); s != nil {
			sg.Scaler = &formattedScalerDescription{Type: s.GetType()}
			decodeNoSyncScalerSettings(s, sg.Scaler)
			decodeRateBasedScalerSettings(s, sg.Scaler)
		}
		out.ScalingGroups[name] = sg
	}
	return out
}

// scalerSummary returns a scaler's type followed by the settings that are set,
// such as "no-sync (scale_up_backlog_threshold=2, max_worker_lifetime_ms=300000)".
func scalerSummary(fs *formattedScalerDescription) string {
	var parts []string
	addInt := func(key string, v *int64) {
		if v != nil {
			parts = append(parts, fmt.Sprintf("%s=%d", key, *v))
		}
	}
	addInt("scale_up_backlog_threshold", fs.ScaleUpBacklogThreshold)
	addInt("scale_up_cooloff_ms", fs.ScaleUpCooloffMs)
	addInt("max_worker_lifetime_ms", fs.MaxWorkerLifetimeMs)
	addInt("metrics_poll_interval_ms", fs.MetricsPollIntervalMs)
	if v := fs.ScaleUpDispatchRateEpsilon; v != nil {
		parts = append(parts, "scale_up_dispatch_rate_epsilon="+strconv.FormatFloat(*v, 'g', -1, 64))
	}
	addInt("scale_up_dispatch_rate_epsilon_confirm_ms", fs.ScaleUpDispatchRateEpsilonConfirmMs)
	addInt("suppress_scale_up_ms", fs.SuppressScaleUpMs)
	addInt("suppress_poll_interval_ms", fs.SuppressPollIntervalMs)
	// The rate-based scaler's settings, named after their flags.
	addInt("min_instances", fs.MinInstances)
	addInt("max_instances", fs.MaxInstances)
	addInt("initial_instances", fs.InitialInstances)
	if v := fs.UtilizationTarget; v != nil {
		parts = append(parts, "utilization_target="+strconv.FormatFloat(*v, 'g', -1, 64))
	}
	addInt("scale_down_stabilization_ms", fs.ScaleDownStabilizationMs)
	addInt("scale_up_cooldown_ms", fs.ScaleUpCooldownMs)
	addInt("scale_down_cooldown_ms", fs.ScaleDownCooldownMs)
	if v := fs.InvokePerTask; v != nil {
		parts = append(parts, scalerKeyInvokePerTask+"="+strconv.FormatBool(*v))
	}
	if len(parts) == 0 {
		return fs.Type
	}
	return fs.Type + " (" + strings.Join(parts, ", ") + ")"
}

func decodeNoSyncScalerSettings(s *computepb.ComputeScaler, fs *formattedScalerDescription) {
	if s.GetType() != noSyncScalerType || s.GetDetails() == nil {
		return
	}
	var m map[string]any
	if err := converter.GetDefaultDataConverter().FromPayload(s.GetDetails(), &m); err != nil {
		return
	}
	count := func(key string) *int64 {
		if v, ok := scalerCountFromMap(m, key); ok {
			return &v
		}
		return nil
	}
	fs.ScaleUpBacklogThreshold = count("scale_up_backlog_threshold")
	fs.ScaleUpCooloffMs = count("scale_up_cooloff_ms")
	fs.MaxWorkerLifetimeMs = count("max_worker_lifetime_ms")
	fs.MetricsPollIntervalMs = count("metrics_poll_interval_ms")
	if v, ok := scalerFloatFromMap(m, "scale_up_dispatch_rate_epsilon"); ok {
		fs.ScaleUpDispatchRateEpsilon = &v
	}
	fs.ScaleUpDispatchRateEpsilonConfirmMs = count("scale_up_dispatch_rate_epsilon_confirm_ms")
	fs.SuppressScaleUpMs = count("suppress_scale_up_ms")
	fs.SuppressPollIntervalMs = count("suppress_poll_interval_ms")
	if v, ok := m[scalerKeyInvokePerTask].(bool); ok {
		fs.InvokePerTask = &v
	}
}

// The worker controller's rate-based scaler, which sizes a set of Workers, such
// as a GCP Cloud Run worker pool.
const rateBasedScalerType = "rate-based"

func decodeRateBasedScalerSettings(s *computepb.ComputeScaler, fs *formattedScalerDescription) {
	if s.GetType() != rateBasedScalerType || s.GetDetails() == nil {
		return
	}
	var m map[string]any
	if err := converter.GetDefaultDataConverter().FromPayload(s.GetDetails(), &m); err != nil {
		return
	}
	count := func(key string) *int64 {
		if v, ok := scalerCountFromMap(m, key); ok {
			return &v
		}
		return nil
	}
	fs.MinInstances = count(scalerKeyMinCount)
	fs.MaxInstances = count(scalerKeyMaxCount)
	fs.InitialInstances = count(scalerKeyInitialCount)
	if v, ok := scalerFloatFromMap(m, scalerKeyUtilizationTarget); ok {
		fs.UtilizationTarget = &v
	}
	fs.ScaleDownStabilizationMs = count(scalerKeyNoSyncQuietMs)
	fs.ScaleUpCooldownMs = count("scale_up_cooldown_ms")
	fs.ScaleDownCooldownMs = count("scale_down_cooldown_ms")
	fs.MetricsPollIntervalMs = count("metrics_poll_interval_ms")
}

type formattedDrainageInfo struct {
	DrainageStatus  string     `json:"drainageStatus"`
	LastChangedTime *time.Time `json:"lastChangedTime,omitempty"`
	LastCheckedTime *time.Time `json:"lastCheckedTime,omitempty"`
}

type formattedTaskQueueInfoRowType struct {
	Name               string                                 `json:"name"`
	Type               string                                 `json:"type"`
	Stats              *formattedVersionStatsRowType          `json:"stats,omitempty"`
	StatsByPriorityKey map[int32]formattedVersionStatsRowType `json:"statsByPriorityKey,omitempty"`
}

type formattedVersionStatsRowType struct {
	ApproximateBacklogCount int64         `json:"approximateBacklogCount"`
	ApproximateBacklogAge   time.Duration `json:"approximateBacklogAge"`
	BacklogIncreaseRate     float32       `json:"backlogIncreaseRate"`
	TasksAddRate            float32       `json:"tasksAddRate"`
	TasksDispatchRate       float32       `json:"tasksDispatchRate"`
}

// Text display types for task queue info (flattened stats)
type taskQueueDisplayRowBasic struct {
	Name string
	Type string
}

type taskQueueDisplayRowWithStats struct {
	Name                    string
	Type                    string
	ApproximateBacklogCount int64   `cli:",align=right"`
	ApproximateBacklogAge   string  `cli:",align=right"`
	BacklogIncreaseRate     float32 `cli:",align=right"`
	TasksAddRate            float32 `cli:",align=right"`
	TasksDispatchRate       float32 `cli:",align=right"`
}

type priorityStatsDisplayRow struct {
	Priority                int32   `cli:",align=right"`
	ApproximateBacklogCount int64   `cli:",align=right"`
	ApproximateBacklogAge   string  `cli:",align=right"`
	BacklogIncreaseRate     float32 `cli:",align=right"`
	TasksAddRate            float32 `cli:",align=right"`
	TasksDispatchRate       float32 `cli:",align=right"`
}

type formattedWorkerDeploymentVersionInfoType struct {
	DeploymentName       string                          `json:"deploymentName"`
	BuildID              string                          `json:"BuildID"`
	Status               string                          `json:"status"`
	CreateTime           time.Time                       `json:"createTime"`
	RoutingChangedTime   *time.Time                      `json:"routingChangedTime,omitempty"`
	CurrentSinceTime     *time.Time                      `json:"currentSinceTime,omitempty"`
	RampingSinceTime     *time.Time                      `json:"rampingSinceTime,omitempty"`
	RampPercentage       float32                         `json:"rampPercentage"`
	DrainageInfo         *formattedDrainageInfo          `json:"drainageInfo,omitempty"`
	LastModifierIdentity string                          `json:"lastModifierIdentity,omitempty"`
	TaskQueuesInfos      []formattedTaskQueueInfoRowType `json:"taskQueuesInfos"`
	Metadata             map[string]*commonpb.Payload    `json:"metadata"`
	ComputeConfig        *formattedComputeConfig         `json:"computeConfig,omitempty"`
}

type formattedComputeConfig struct {
	ScalingGroups map[string]formattedComputeConfigScalingGroup `json:"scalingGroups"`
}

type formattedComputeConfigScalingGroup struct {
	RegionId string                          `json:"regionId,omitempty"`
	Provider *formattedComputeConfigProvider `json:"provider,omitempty"`
	Scaler   *formattedComputeConfigScaler   `json:"scaler,omitempty"`
}

type formattedComputeConfigProvider struct {
	Type string `json:"type"`
}

type formattedComputeConfigScaler struct {
	Type                   string   `json:"type"`
	MinInstances           *int64   `json:"minInstances,omitempty"`
	MaxInstances           *int64   `json:"maxInstances,omitempty"`
	InitialInstances       *int64   `json:"initialInstances,omitempty"`
	UtilizationTarget      *float64 `json:"utilizationTarget,omitempty"`
	ScaleDownStabilization string   `json:"scaleDownStabilization,omitempty"`
}

// Proto-based conversion functions for describe-version command
// These functions convert gRPC proto types directly, avoiding SDK type dependencies.

func drainageStatusProtoToStr(status enumspb.VersionDrainageStatus) (string, error) {
	switch status {
	case enumspb.VERSION_DRAINAGE_STATUS_UNSPECIFIED:
		return "unspecified", nil
	case enumspb.VERSION_DRAINAGE_STATUS_DRAINING:
		return "draining", nil
	case enumspb.VERSION_DRAINAGE_STATUS_DRAINED:
		return "drained", nil
	default:
		return "", fmt.Errorf("unrecognized drainage status: %d", status)
	}
}

// versionStatusProtoToStr converts a version status to a lowercase string, e.g.
// WORKER_DEPLOYMENT_VERSION_STATUS_CURRENT becomes "current". Values unknown to
// this CLI fall back to their numeric enum string rather than failing.
func versionStatusProtoToStr(status enumspb.WorkerDeploymentVersionStatus) string {
	return strings.ToLower(strings.TrimPrefix(status.String(), "WORKER_DEPLOYMENT_VERSION_STATUS_"))
}

func taskQueueTypeProtoToStr(taskQueueType enumspb.TaskQueueType) (string, error) {
	switch taskQueueType {
	case enumspb.TASK_QUEUE_TYPE_UNSPECIFIED:
		return "unspecified", nil
	case enumspb.TASK_QUEUE_TYPE_WORKFLOW:
		return "workflow", nil
	case enumspb.TASK_QUEUE_TYPE_ACTIVITY:
		return "activity", nil
	case enumspb.TASK_QUEUE_TYPE_NEXUS:
		return "nexus", nil
	default:
		return "", fmt.Errorf("unrecognized task queue type: %d", taskQueueType)
	}
}

func formatVersionStatsProto(tqStats *taskqueuepb.TaskQueueStats) formattedVersionStatsRowType {
	if tqStats == nil {
		return formattedVersionStatsRowType{}
	}
	return formattedVersionStatsRowType{
		ApproximateBacklogCount: tqStats.ApproximateBacklogCount,
		ApproximateBacklogAge:   tqStats.ApproximateBacklogAge.AsDuration(),
		// BacklogIncreaseRate is computed as TasksAddRate - TasksDispatchRate (same as SDK)
		BacklogIncreaseRate: tqStats.TasksAddRate - tqStats.TasksDispatchRate,
		TasksAddRate:        tqStats.TasksAddRate,
		TasksDispatchRate:   tqStats.TasksDispatchRate,
	}
}

func formatTaskQueuesInfosProto(tqis []*workflowservice.DescribeWorkerDeploymentVersionResponse_VersionTaskQueue, includeStats bool) ([]formattedTaskQueueInfoRowType, error) {
	var tqiRows []formattedTaskQueueInfoRowType
	for _, tqi := range tqis {
		tqTypeStr, err := taskQueueTypeProtoToStr(tqi.GetType())
		if err != nil {
			return tqiRows, err
		}

		row := formattedTaskQueueInfoRowType{
			Name: tqi.GetName(),
			Type: tqTypeStr,
		}

		if includeStats {
			fVersionStats := formatVersionStatsProto(tqi.GetStats())
			row.Stats = &fVersionStats

			if len(tqi.GetStatsByPriorityKey()) > 0 {
				fVersionStatsByPriorityKey := map[int32]formattedVersionStatsRowType{}
				for k, v := range tqi.GetStatsByPriorityKey() {
					fVersionStatsByPriorityKey[k] = formatVersionStatsProto(v)
				}
				row.StatsByPriorityKey = fVersionStatsByPriorityKey
			}
		}

		tqiRows = append(tqiRows, row)
	}
	return tqiRows, nil
}

// optionalTimestampToTime converts a timestamp that the server may leave unset
// (e.g. RampingSinceTime for a version that was never ramped) to a time.Time.
// Both a nil timestamp and the Unix epoch are treated as unset and return the
// zero time.Time, so that text output omits the field instead of rendering it
// as "a long while ago".
func optionalTimestampToTime(t *timestamppb.Timestamp) time.Time {
	if t == nil || (t.GetSeconds() == 0 && t.GetNanos() == 0) {
		return time.Time{}
	}
	return t.AsTime()
}

// optionalTimestampToTimePtr is like optionalTimestampToTime but returns nil for
// an unset timestamp, so that JSON output omits the field.
func optionalTimestampToTimePtr(t *timestamppb.Timestamp) *time.Time {
	tm := optionalTimestampToTime(t)
	if tm.IsZero() {
		return nil
	}
	return &tm
}

func formatDrainageInfoProto(drainageInfo *deploymentpb.VersionDrainageInfo) (*formattedDrainageInfo, error) {
	if drainageInfo == nil {
		return nil, nil
	}

	drainageStr, err := drainageStatusProtoToStr(drainageInfo.GetStatus())
	if err != nil {
		return nil, err
	}

	return &formattedDrainageInfo{
		DrainageStatus:  drainageStr,
		LastChangedTime: optionalTimestampToTimePtr(drainageInfo.GetLastChangedTime()),
		LastCheckedTime: optionalTimestampToTimePtr(drainageInfo.GetLastCheckedTime()),
	}, nil
}

// Config keys for the WCI rate-based scaler, shared by the build path
// (gcpCloudRunScalerDetails) and the read path (decodeScalerSettings) so the two
// never drift, plus the no-sync scaler's invoke_per_task key, which makes WCI
// invoke once per no-sync task, with no cooloff or suppression on task-add.
// Mirrors:
// https://github.com/temporalio/temporal-auto-scaled-workers/blob/main/wci/workflow/scaling_algorithm/rate_based.go
// https://github.com/temporalio/temporal-auto-scaled-workers/blob/main/wci/workflow/scaling_algorithm/no_sync_match.go
const (
	scalerKeyMinCount          = "min_count"
	scalerKeyMaxCount          = "max_count"
	scalerKeyInitialCount      = "initial_count"
	scalerKeyUtilizationTarget = "utilization_target"
	scalerKeyNoSyncQuietMs     = "no_sync_quiet_ms"
	scalerKeyInvokePerTask     = "invoke_per_task"
)

// scalerCountFromMap reads an integer worker-count value from a decoded scaler
// details map. The default data converter round-trips JSON numbers as float64,
// so that case is handled alongside the native int types.
func scalerCountFromMap(m map[string]any, key string) (int64, bool) {
	switch n := m[key].(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

// scalerFloatFromMap reads a fractional value (e.g. utilization_target) from a
// decoded scaler details map. JSON numbers decode as float64.
func scalerFloatFromMap(m map[string]any, key string) (float64, bool) {
	switch n := m[key].(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	default:
		return 0, false
	}
}

// scalerSettings holds the rate-based scaler settings surfaced for display. Each
// field is nil when the corresponding key is absent from the scaler details.
type scalerSettings struct {
	minInstances           *int64
	maxInstances           *int64
	initialInstances       *int64
	utilizationTarget      *float64
	scaleDownStabilization *time.Duration
}

// decodeScalerSettings extracts the rate-based scaler settings from a
// ComputeScaler's details payload for display. Best-effort: returns zero-value
// (all-nil) settings when the scaler, its details, or a key is absent, or when
// the payload cannot be decoded, so read paths never fail on an unexpected shape.
func decodeScalerSettings(s *computepb.ComputeScaler) scalerSettings {
	var out scalerSettings
	details := s.GetDetails()
	if details == nil {
		return out
	}
	var m map[string]any
	if err := converter.GetDefaultDataConverter().FromPayload(details, &m); err != nil {
		return out
	}
	if v, ok := scalerCountFromMap(m, scalerKeyMinCount); ok {
		out.minInstances = &v
	}
	if v, ok := scalerCountFromMap(m, scalerKeyMaxCount); ok {
		out.maxInstances = &v
	}
	if v, ok := scalerCountFromMap(m, scalerKeyInitialCount); ok {
		out.initialInstances = &v
	}
	if v, ok := scalerFloatFromMap(m, scalerKeyUtilizationTarget); ok {
		out.utilizationTarget = &v
	}
	if v, ok := scalerCountFromMap(m, scalerKeyNoSyncQuietMs); ok {
		// The WCI key is stored in milliseconds; surface it as a duration to match
		// how the CLI renders other duration fields (e.g. ApproximateBacklogAge).
		d := time.Duration(v) * time.Millisecond
		out.scaleDownStabilization = &d
	}
	return out
}

func formatComputeConfigProto(cc *computepb.ComputeConfig) *formattedComputeConfig {
	if cc == nil {
		return nil
	}
	msgSGs := cc.GetScalingGroups()
	if len(msgSGs) == 0 {
		return nil
	}
	sgs := make(map[string]formattedComputeConfigScalingGroup, len(msgSGs))
	for name, msgSG := range msgSGs {
		p := msgSG.GetProvider()
		s := msgSG.GetScaler()
		if p == nil && s == nil {
			continue
		}
		sg := formattedComputeConfigScalingGroup{RegionId: strings.Join(msgSG.GetRegionIds(), ", ")}
		if p != nil {
			sg.Provider = &formattedComputeConfigProvider{
				Type: p.GetType(),
			}
		}
		if s != nil {
			fs := &formattedComputeConfigScaler{Type: s.GetType()}
			set := decodeScalerSettings(s)
			fs.MinInstances = set.minInstances
			fs.MaxInstances = set.maxInstances
			fs.InitialInstances = set.initialInstances
			fs.UtilizationTarget = set.utilizationTarget
			if set.scaleDownStabilization != nil {
				fs.ScaleDownStabilization = formatDuration(*set.scaleDownStabilization)
			}
			sg.Scaler = fs
		}
		sgs[name] = sg
	}
	return &formattedComputeConfig{
		ScalingGroups: sgs,
	}
}

// workerDeploymentVersionInfoProtoToRows converts gRPC proto types to formatted types for display.
func workerDeploymentVersionInfoProtoToRows(deploymentInfo *deploymentpb.WorkerDeploymentVersionInfo, taskQueueInfos []*workflowservice.DescribeWorkerDeploymentVersionResponse_VersionTaskQueue, includeStats bool) (formattedWorkerDeploymentVersionInfoType, error) {
	tqi, err := formatTaskQueuesInfosProto(taskQueueInfos, includeStats)
	if err != nil {
		return formattedWorkerDeploymentVersionInfoType{}, err
	}

	drainage, err := formatDrainageInfoProto(deploymentInfo.GetDrainageInfo())
	if err != nil {
		return formattedWorkerDeploymentVersionInfoType{}, err
	}

	computeConfig := formatComputeConfigProto(deploymentInfo.GetComputeConfig())

	return formattedWorkerDeploymentVersionInfoType{
		DeploymentName:       deploymentInfo.GetDeploymentVersion().GetDeploymentName(),
		BuildID:              deploymentInfo.GetDeploymentVersion().GetBuildId(),
		Status:               versionStatusProtoToStr(deploymentInfo.GetStatus()),
		CreateTime:           deploymentInfo.GetCreateTime().AsTime(),
		RoutingChangedTime:   optionalTimestampToTimePtr(deploymentInfo.GetRoutingChangedTime()),
		CurrentSinceTime:     optionalTimestampToTimePtr(deploymentInfo.GetCurrentSinceTime()),
		RampingSinceTime:     optionalTimestampToTimePtr(deploymentInfo.GetRampingSinceTime()),
		RampPercentage:       deploymentInfo.GetRampPercentage(),
		DrainageInfo:         drainage,
		LastModifierIdentity: deploymentInfo.GetLastModifierIdentity(),
		TaskQueuesInfos:      tqi,
		Metadata:             deploymentInfo.GetMetadata().GetEntries(),
		ComputeConfig:        computeConfig,
	}, nil
}

func computeConfigSummaryStr(cc *computepb.ComputeConfig) string {
	if cc == nil {
		return ""
	}
	summaries := []string{}
	for _, sg := range cc.GetScalingGroups() {
		p := sg.GetProvider()
		if p == nil {
			continue
		}
		summary := p.GetType()
		// Append whichever scaler settings are present so the one-line summary
		// reflects the configured limits (ordered min, initial, max, utilization,
		// scale-down-stabilization).
		set := decodeScalerSettings(sg.GetScaler())
		parts := []string{}
		if set.minInstances != nil {
			parts = append(parts, fmt.Sprintf("min %d", *set.minInstances))
		}
		if set.initialInstances != nil {
			parts = append(parts, fmt.Sprintf("initial %d", *set.initialInstances))
		}
		if set.maxInstances != nil {
			parts = append(parts, fmt.Sprintf("max %d", *set.maxInstances))
		}
		if set.utilizationTarget != nil {
			parts = append(parts, fmt.Sprintf("utilization %g", *set.utilizationTarget))
		}
		if set.scaleDownStabilization != nil {
			parts = append(parts, fmt.Sprintf("scale-down-stabilization %s", formatDuration(*set.scaleDownStabilization)))
		}
		if len(parts) > 0 {
			summary = fmt.Sprintf("%s (%s)", summary, strings.Join(parts, ", "))
		}
		if !slices.Contains(summaries, summary) {
			summaries = append(summaries, summary)
		}
	}
	return strings.Join(summaries, ",")
}

// printWorkerDeploymentVersionInfoProto prints worker deployment version info from proto types.
func printWorkerDeploymentVersionInfoProto(cctx *CommandContext, deploymentInfo *deploymentpb.WorkerDeploymentVersionInfo, taskQueueInfos []*workflowservice.DescribeWorkerDeploymentVersionResponse_VersionTaskQueue, msg string, opts printVersionInfoOptions) error {
	fDeploymentInfo, err := workerDeploymentVersionInfoProtoToRows(deploymentInfo, taskQueueInfos, opts.showStats)
	if err != nil {
		return err
	}

	if !cctx.JSONOutput {
		cctx.Printer.Println(color.MagentaString(msg))
		var drainageStr string
		var drainageLastChangedTime, drainageLastCheckedTime *time.Time
		if drainage := fDeploymentInfo.DrainageInfo; drainage != nil {
			drainageStr = drainage.DrainageStatus
			drainageLastChangedTime = drainage.LastChangedTime
			drainageLastCheckedTime = drainage.LastCheckedTime
		}
		computeConfigSummary := computeConfigSummaryStr(deploymentInfo.GetComputeConfig())

		printMe := struct {
			DeploymentName          string
			BuildID                 string
			Status                  string
			CreateTime              time.Time
			RoutingChangedTime      *time.Time `cli:",cardOmitEmpty"`
			CurrentSinceTime        *time.Time `cli:",cardOmitEmpty"`
			RampingSinceTime        *time.Time `cli:",cardOmitEmpty"`
			RampPercentage          float32
			DrainageStatus          string                       `cli:",cardOmitEmpty"`
			DrainageLastChangedTime *time.Time                   `cli:",cardOmitEmpty"`
			DrainageLastCheckedTime *time.Time                   `cli:",cardOmitEmpty"`
			LastModifierIdentity    string                       `cli:",cardOmitEmpty"`
			Metadata                map[string]*commonpb.Payload `cli:",cardOmitEmpty"`
			ComputeConfigSummary    string                       `cli:",cardOmitEmpty"`
		}{
			DeploymentName:          fDeploymentInfo.DeploymentName,
			BuildID:                 fDeploymentInfo.BuildID,
			Status:                  fDeploymentInfo.Status,
			CreateTime:              fDeploymentInfo.CreateTime,
			RoutingChangedTime:      fDeploymentInfo.RoutingChangedTime,
			CurrentSinceTime:        fDeploymentInfo.CurrentSinceTime,
			RampingSinceTime:        fDeploymentInfo.RampingSinceTime,
			RampPercentage:          fDeploymentInfo.RampPercentage,
			DrainageStatus:          drainageStr,
			DrainageLastChangedTime: drainageLastChangedTime,
			DrainageLastCheckedTime: drainageLastCheckedTime,
			LastModifierIdentity:    fDeploymentInfo.LastModifierIdentity,
			Metadata:                fDeploymentInfo.Metadata,
			ComputeConfigSummary:    computeConfigSummary,
		}
		err := cctx.Printer.PrintStructured(printMe, printer.StructuredOptions{})
		if err != nil {
			return fmt.Errorf("displaying worker deployment version info failed: %w", err)
		}

		if len(taskQueueInfos) > 0 {
			if err := printTaskQueuesInfo(cctx, fDeploymentInfo.TaskQueuesInfos, opts); err != nil {
				return err
			}
		}

		return nil
	}

	// json output
	return cctx.Printer.PrintStructured(fDeploymentInfo, printer.StructuredOptions{})
}

type printVersionInfoOptions struct {
	showStats bool
}

func formatDurationShort(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	return d.Truncate(time.Millisecond).String()
}

func printTaskQueuesInfo(cctx *CommandContext, taskQueues []formattedTaskQueueInfoRowType, opts printVersionInfoOptions) error {
	cctx.Printer.Println()
	cctx.Printer.Println(color.MagentaString("Task Queues:"))

	if opts.showStats {
		// Show flattened stats in the table
		rows := make([]taskQueueDisplayRowWithStats, 0, len(taskQueues))
		for _, tq := range taskQueues {
			row := taskQueueDisplayRowWithStats{
				Name: tq.Name,
				Type: tq.Type,
			}
			if tq.Stats != nil {
				row.ApproximateBacklogCount = tq.Stats.ApproximateBacklogCount
				row.ApproximateBacklogAge = formatDurationShort(tq.Stats.ApproximateBacklogAge)
				row.BacklogIncreaseRate = tq.Stats.BacklogIncreaseRate
				row.TasksAddRate = tq.Stats.TasksAddRate
				row.TasksDispatchRate = tq.Stats.TasksDispatchRate
			}
			rows = append(rows, row)
		}
		if err := cctx.Printer.PrintStructured(rows, printer.StructuredOptions{Table: &printer.TableOptions{}}); err != nil {
			return fmt.Errorf("displaying task queues failed: %w", err)
		}

		// Show per-priority stats automatically if any task queue has non-default priority data.
		// Skip if the only priority key is 3 (the default), as that would be redundant.
		for _, tq := range taskQueues {
			if !hasNonDefaultPriorityKeys(tq.StatsByPriorityKey) {
				continue
			}
			cctx.Printer.Println()
			cctx.Printer.Println(color.MagentaString(fmt.Sprintf("Stats by Priority (%s / %s):", tq.Name, tq.Type)))

			// Sort priority keys for consistent output
			priorities := make([]int32, 0, len(tq.StatsByPriorityKey))
			for p := range tq.StatsByPriorityKey {
				priorities = append(priorities, p)
			}
			sortInt32s(priorities)

			priorityRows := make([]priorityStatsDisplayRow, 0, len(priorities))
			for _, p := range priorities {
				stats := tq.StatsByPriorityKey[p]
				priorityRows = append(priorityRows, priorityStatsDisplayRow{
					Priority:                p,
					ApproximateBacklogCount: stats.ApproximateBacklogCount,
					ApproximateBacklogAge:   formatDurationShort(stats.ApproximateBacklogAge),
					BacklogIncreaseRate:     stats.BacklogIncreaseRate,
					TasksAddRate:            stats.TasksAddRate,
					TasksDispatchRate:       stats.TasksDispatchRate,
				})
			}
			if err := cctx.Printer.PrintStructured(priorityRows, printer.StructuredOptions{Table: &printer.TableOptions{}}); err != nil {
				return fmt.Errorf("displaying priority stats failed: %w", err)
			}
		}
	} else {
		// Show basic table without stats
		rows := make([]taskQueueDisplayRowBasic, 0, len(taskQueues))
		for _, tq := range taskQueues {
			rows = append(rows, taskQueueDisplayRowBasic{
				Name: tq.Name,
				Type: tq.Type,
			})
		}
		if err := cctx.Printer.PrintStructured(rows, printer.StructuredOptions{Table: &printer.TableOptions{}}); err != nil {
			return fmt.Errorf("displaying task queues failed: %w", err)
		}
	}

	return nil
}

func sortInt32s(s []int32) {
	for i := 0; i < len(s)-1; i++ {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

// defaultPriorityKey is the default priority key value. When this is the only
// priority key present, we skip showing per-priority stats as it would be redundant.
const defaultPriorityKey = 3

// hasNonDefaultPriorityKeys returns true if the map contains any priority keys
// other than the default (3), or contains multiple priority keys.
func hasNonDefaultPriorityKeys(statsByPriorityKey map[int32]formattedVersionStatsRowType) bool {
	if len(statsByPriorityKey) == 0 {
		return false
	}
	if len(statsByPriorityKey) > 1 {
		return true
	}
	// Exactly one key - check if it's the default
	_, hasDefault := statsByPriorityKey[defaultPriorityKey]
	return !hasDefault
}
