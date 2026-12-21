package temporalcli

import (
	"fmt"

	commonpb "go.temporal.io/api/common/v1"
	computepb "go.temporal.io/api/compute/v1"
	"go.temporal.io/sdk/converter"
)

func (c *TemporalWorkerDeploymentVersionComputeConfigAwsAgentcoreCreateCommand) run(cctx *CommandContext, args []string) error {
	provider, err := awsAgentcoreProvider(c.EndpointArn, &c.AwsAssumeRoleOptions)
	if err != nil {
		return err
	}
	scalerDetails, err := agentcoreScalerDetails(&c.NoSyncScalerOptions, true)
	if err != nil {
		return err
	}
	sg, err := noSyncScalingGroup(&c.ScalingGroupOptions, provider, scalerDetails)
	if err != nil {
		return err
	}
	return createVersionWithScalingGroup(cctx, c.Parent.Parent.Parent.Parent.Parent, c.deploymentVersion(), c.ScalingGroup, sg, awsAgentcoreProviderType)
}

func (c *TemporalWorkerDeploymentVersionComputeConfigAwsAgentcoreUpdateCommand) run(cctx *CommandContext, args []string) error {
	provider, err := c.provider()
	if err != nil {
		return err
	}
	// On a provider (re)configuration scaler.details is replaced, so it must
	// carry invoke_per_task even when no scaler flag is passed.
	scalerDetails, err := agentcoreScalerDetails(&c.NoSyncScalerOptions, provider != nil)
	if err != nil {
		return err
	}
	update, err := noSyncScalingGroupUpdate(&c.ScalingGroupOptions, provider, scalerDetails)
	if err != nil {
		return err
	}
	return updateVersionScalingGroup(cctx, c.Parent.Parent.Parent.Parent.Parent, c.deploymentVersion(), c.ScalingGroup, update, awsAgentcoreProviderType)
}

// provider returns the Amazon Bedrock AgentCore provider to set, or nil to leave it
// unchanged. The provider flags are all or nothing, because the provider's
// details are replaced as a whole.
func (c *TemporalWorkerDeploymentVersionComputeConfigAwsAgentcoreUpdateCommand) provider() (*computepb.ComputeProvider, error) {
	endpointArnSet := c.Command.Flags().Changed("endpoint-arn")
	if !endpointArnSet && !c.AwsAssumeRoleOptions.passed() {
		return nil, nil
	}
	if !endpointArnSet {
		return nil, fmt.Errorf("--endpoint-arn is required when changing the provider")
	}
	return awsAgentcoreProvider(c.EndpointArn, &c.AwsAssumeRoleOptions)
}

// The Amazon Bedrock AgentCore Runtime compute provider.
const awsAgentcoreProviderType = "aws-agentcore"

// awsAgentcoreProvider builds the Amazon Bedrock AgentCore compute provider from the
// provider flags. Provider config keys:
// https://github.com/temporalio/temporal-auto-scaled-workers/blob/main/wci/workflow/compute_provider/aws_agentcore.go
func awsAgentcoreProvider(endpointArn string, role *AwsAssumeRoleOptions) (*computepb.ComputeProvider, error) {
	if endpointArn == "" {
		return nil, fmt.Errorf("--endpoint-arn cannot be empty")
	}
	details := map[string]any{"endpoint_arn": endpointArn}
	if err := role.setDetails(details); err != nil {
		return nil, err
	}
	payload, err := converter.GetDefaultDataConverter().ToPayload(details)
	if err != nil {
		return nil, err
	}
	return &computepb.ComputeProvider{Type: awsAgentcoreProviderType, Details: payload}, nil
}

// agentcoreNoSyncPauseFlags are the no-sync flags that pause Worker starts. The
// server rejects them with invoke_per_task, which AgentCore always sets.
var agentcoreNoSyncPauseFlags = []string{
	"scale-up-dispatch-rate-epsilon",
	"scale-up-dispatch-rate-epsilon-confirm-ms",
	"suppress-scale-up-ms",
	"suppress-poll-interval-ms",
}

// agentcoreScalerDetails builds the no-sync scaler details for Amazon Bedrock
// AgentCore: the no-sync flags that are passed plus {"invoke_per_task": true},
// so that the worker controller invokes once per task and each AgentCore
// session gets its own Worker. It returns nil when no scaler flag is passed and
// always is false, so an update leaves scaler.details unchanged.
func agentcoreScalerDetails(o *NoSyncScalerOptions, always bool) (*commonpb.Payload, error) {
	for _, flag := range agentcoreNoSyncPauseFlags {
		if o.FlagSet.Changed(flag) {
			return nil, fmt.Errorf("--%s is not supported for %s, whose scaler invokes once per task", flag, awsAgentcoreProviderType)
		}
	}
	details := o.detailsMap()
	if len(details) == 0 && !always {
		return nil, nil
	}
	details[scalerKeyInvokePerTask] = true
	return converter.GetDefaultDataConverter().ToPayload(details)
}
