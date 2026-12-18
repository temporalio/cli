package temporalcli

import (
	"errors"
	"fmt"
	"time"

	"github.com/fatih/color"
	"github.com/google/uuid"
	"github.com/temporalio/cli/internal/printer"
	"go.temporal.io/api/common/v1"
	commonpb "go.temporal.io/api/common/v1"
	computepb "go.temporal.io/api/compute/v1"
	"go.temporal.io/api/deployment/v1"
	deploymentpb "go.temporal.io/api/deployment/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/worker"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

type versionSummariesRowType struct {
	DeploymentName string    `json:"deploymentName"`
	BuildID        string    `json:"BuildID"`
	DrainageStatus string    `json:"drainageStatus"`
	CreateTime     time.Time `json:"createTime"`
}

type formattedRoutingConfigType struct {
	CurrentVersionDeploymentName        string    `json:"currentVersionDeploymentName"`
	CurrentVersionBuildID               string    `json:"currentVersionBuildID"`
	RampingVersionDeploymentName        string    `json:"rampingVersionDeploymentName"`
	RampingVersionBuildID               string    `json:"rampingVersionBuildID"`
	RampingVersionPercentage            float32   `json:"rampingVersionPercentage"`
	CurrentVersionChangedTime           time.Time `json:"currentVersionChangedTime"`
	RampingVersionChangedTime           time.Time `json:"rampingVersionChangedTime"`
	RampingVersionPercentageChangedTime time.Time `json:"rampingVersionPercentageChangedTime"`
}

type formattedWorkerDeploymentInfoType struct {
	Name                 string                     `json:"name"`
	CreateTime           time.Time                  `json:"createTime"`
	LastModifierIdentity string                     `json:"lastModifierIdentity"`
	RoutingConfig        formattedRoutingConfigType `json:"routingConfig"`
	VersionSummaries     []versionSummariesRowType  `json:"versionSummaries"`
	ManagerIdentity      string                     `json:"managerIdentity"`
}

type formattedWorkerDeploymentListEntryType struct {
	Name                         string
	CreateTime                   time.Time
	CurrentVersionDeploymentName string  `cli:",cardOmitEmpty"`
	CurrentVersionBuildID        string  `cli:",cardOmitEmpty"`
	RampingVersionDeploymentName string  `cli:",cardOmitEmpty"`
	RampingVersionBuildID        string  `cli:",cardOmitEmpty"`
	RampingVersionPercentage     float32 `cli:",cardOmitEmpty"`
}

func drainageStatusToStr(drainage client.WorkerDeploymentVersionDrainageStatus) (string, error) {
	switch drainage {
	case client.WorkerDeploymentVersionDrainageStatusUnspecified:
		return "unspecified", nil
	case client.WorkerDeploymentVersionDrainageStatusDraining:
		return "draining", nil
	case client.WorkerDeploymentVersionDrainageStatusDrained:
		return "drained", nil
	default:
		return "", fmt.Errorf("unrecognized drainage status: %d", drainage)
	}
}

func formatVersionSummaries(vss []client.WorkerDeploymentVersionSummary) ([]versionSummariesRowType, error) {
	var vsRows []versionSummariesRowType
	for _, vs := range vss {
		drainageStr, err := drainageStatusToStr(vs.DrainageStatus)
		if err != nil {
			return vsRows, err
		}
		vsRows = append(vsRows, versionSummariesRowType{
			DeploymentName: vs.Version.DeploymentName,
			BuildID:        vs.Version.BuildID,
			CreateTime:     vs.CreateTime,
			DrainageStatus: drainageStr,
		})
	}
	return vsRows, nil
}

func formatRoutingConfig(rc client.WorkerDeploymentRoutingConfig) (formattedRoutingConfigType, error) {
	cvdn := ""
	cvbid := ""
	rvdn := ""
	rvbid := ""
	if rc.CurrentVersion != nil {
		cvdn = rc.CurrentVersion.DeploymentName
		cvbid = rc.CurrentVersion.BuildID
	}
	if rc.RampingVersion != nil {
		rvdn = rc.RampingVersion.DeploymentName
		rvbid = rc.RampingVersion.BuildID
	}
	return formattedRoutingConfigType{
		CurrentVersionDeploymentName:        cvdn,
		CurrentVersionBuildID:               cvbid,
		RampingVersionDeploymentName:        rvdn,
		RampingVersionBuildID:               rvbid,
		RampingVersionPercentage:            rc.RampingVersionPercentage,
		CurrentVersionChangedTime:           rc.CurrentVersionChangedTime,
		RampingVersionChangedTime:           rc.RampingVersionChangedTime,
		RampingVersionPercentageChangedTime: rc.RampingVersionPercentageChangedTime,
	}, nil
}

func workerDeploymentInfoToRows(deploymentInfo client.WorkerDeploymentInfo) (formattedWorkerDeploymentInfoType, error) {
	vs, err := formatVersionSummaries(deploymentInfo.VersionSummaries)
	if err != nil {
		return formattedWorkerDeploymentInfoType{}, err
	}

	rc, err := formatRoutingConfig(deploymentInfo.RoutingConfig)
	if err != nil {
		return formattedWorkerDeploymentInfoType{}, err
	}

	return formattedWorkerDeploymentInfoType{
		Name:                 deploymentInfo.Name,
		LastModifierIdentity: deploymentInfo.LastModifierIdentity,
		CreateTime:           deploymentInfo.CreateTime,
		RoutingConfig:        rc,
		VersionSummaries:     vs,
		ManagerIdentity:      deploymentInfo.ManagerIdentity,
	}, nil
}

func printWorkerDeploymentInfo(cctx *CommandContext, deploymentInfo client.WorkerDeploymentInfo, msg string) error {

	fDeploymentInfo, err := workerDeploymentInfoToRows(deploymentInfo)
	if err != nil {
		return err
	}

	if !cctx.JSONOutput {
		cctx.Printer.Println(color.MagentaString(msg))
		curVerDepName := ""
		curVerBuildId := ""
		rampVerDepName := ""
		rampVerBuildId := ""
		if deploymentInfo.RoutingConfig.CurrentVersion != nil {
			curVerDepName = deploymentInfo.RoutingConfig.CurrentVersion.DeploymentName
			curVerBuildId = deploymentInfo.RoutingConfig.CurrentVersion.BuildID
		}
		if deploymentInfo.RoutingConfig.RampingVersion != nil {
			rampVerDepName = deploymentInfo.RoutingConfig.RampingVersion.DeploymentName
			rampVerBuildId = deploymentInfo.RoutingConfig.RampingVersion.BuildID
		}
		printMe := struct {
			Name                                string
			CreateTime                          time.Time
			LastModifierIdentity                string    `cli:",cardOmitEmpty"`
			ManagerIdentity                     string    `cli:",cardOmitEmpty"`
			CurrentVersionDeploymentName        string    `cli:",cardOmitEmpty"`
			CurrentVersionBuildID               string    `cli:",cardOmitEmpty"`
			RampingVersionDeploymentName        string    `cli:",cardOmitEmpty"`
			RampingVersionBuildID               string    `cli:",cardOmitEmpty"`
			RampingVersionPercentage            float32   `cli:",cardOmitEmpty"`
			CurrentVersionChangedTime           time.Time `cli:",cardOmitEmpty"`
			RampingVersionChangedTime           time.Time `cli:",cardOmitEmpty"`
			RampingVersionPercentageChangedTime time.Time `cli:",cardOmitEmpty"`
		}{
			Name:                                deploymentInfo.Name,
			CreateTime:                          deploymentInfo.CreateTime,
			LastModifierIdentity:                deploymentInfo.LastModifierIdentity,
			ManagerIdentity:                     deploymentInfo.ManagerIdentity,
			CurrentVersionDeploymentName:        curVerDepName,
			CurrentVersionBuildID:               curVerBuildId,
			RampingVersionDeploymentName:        rampVerDepName,
			RampingVersionBuildID:               rampVerBuildId,
			RampingVersionPercentage:            deploymentInfo.RoutingConfig.RampingVersionPercentage,
			CurrentVersionChangedTime:           deploymentInfo.RoutingConfig.CurrentVersionChangedTime,
			RampingVersionChangedTime:           deploymentInfo.RoutingConfig.RampingVersionChangedTime,
			RampingVersionPercentageChangedTime: deploymentInfo.RoutingConfig.RampingVersionPercentageChangedTime,
		}
		err := cctx.Printer.PrintStructured(printMe, printer.StructuredOptions{})
		if err != nil {
			return fmt.Errorf("displaying worker deployment info failed: %w", err)
		}

		if len(deploymentInfo.VersionSummaries) > 0 {
			cctx.Printer.Println()
			cctx.Printer.Println(color.MagentaString("Version Summaries:"))
			err := cctx.Printer.PrintStructured(
				fDeploymentInfo.VersionSummaries,
				printer.StructuredOptions{Table: &printer.TableOptions{}},
			)
			if err != nil {
				return fmt.Errorf("displaying version summaries failed: %w", err)
			}
		}

		return nil
	}

	// json output
	return cctx.Printer.PrintStructured(fDeploymentInfo, printer.StructuredOptions{})
}

type getDeploymentConflictTokenOptions struct {
	safeMode        bool
	safeModeMessage string
	deploymentName  string
}

func (c *TemporalWorkerDeploymentCommand) getConflictToken(cctx *CommandContext, options *getDeploymentConflictTokenOptions) ([]byte, error) {
	cl, err := dialClient(cctx, &c.Parent.ClientOptions)
	if err != nil {
		return nil, err
	}
	defer cl.Close()

	dHandle := cl.WorkerDeploymentClient().GetHandle(options.deploymentName)

	resp, err := dHandle.Describe(cctx, client.WorkerDeploymentDescribeOptions{})
	if err != nil {
		return nil, fmt.Errorf("unable to get deployment conflict token: %w", err)
	}

	if options.safeMode {
		// duplicate `cctx.promptYes` check to avoid printing deployment info with json
		if cctx.JSONOutput {
			return nil, fmt.Errorf("must bypass prompts when using JSON output")
		}
		err = printWorkerDeploymentInfo(cctx, resp.Info, "Worker Deployment Before Update:")
		if err != nil {
			return nil, fmt.Errorf("displaying deployment failed: %w", err)
		}

		yes, err := cctx.promptYes(
			fmt.Sprintf("Continue with set %v? y/N", options.safeModeMessage),
			false,
		)
		if err != nil {
			return nil, err
		} else if !yes {
			return nil, fmt.Errorf("user denied confirmation")
		}
	}

	return resp.ConflictToken, nil
}

func (c *TemporalWorkerDeploymentCreateCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	ns := c.Parent.Parent.Namespace
	identity := c.Parent.Parent.Identity
	deploymentName := c.Name
	requestID := uuid.NewString()

	request := &workflowservice.CreateWorkerDeploymentRequest{
		Namespace:      ns,
		DeploymentName: deploymentName,
		Identity:       identity,
		RequestId:      requestID,
	}

	_, err = cl.WorkflowService().CreateWorkerDeployment(cctx, request)
	if err != nil {
		return fmt.Errorf("error creating worker deployment: %w", err)
	}

	cctx.Printer.Println("Successfully created worker deployment")
	return nil
}

func (c *TemporalWorkerDeploymentDescribeCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	dHandle := cl.WorkerDeploymentClient().GetHandle(c.Name)
	resp, err := dHandle.Describe(cctx, client.WorkerDeploymentDescribeOptions{})
	if err != nil {
		return fmt.Errorf("error describing worker deployment: %w", err)
	}
	err = printWorkerDeploymentInfo(cctx, resp.Info, "Worker Deployment:")
	if err != nil {
		return err
	}

	return nil
}

func (c *TemporalWorkerDeploymentDeleteCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	_, err = cl.WorkerDeploymentClient().Delete(cctx, client.WorkerDeploymentDeleteOptions{
		Name:     c.Name,
		Identity: c.Parent.Parent.Identity,
	})
	if err != nil {
		return fmt.Errorf("error deleting worker deployment: %w", err)
	}

	cctx.Printer.Println("Successfully deleted worker deployment")
	return nil
}

func (c *TemporalWorkerDeploymentListCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	res, err := cl.WorkerDeploymentClient().List(cctx, client.WorkerDeploymentListOptions{})
	if err != nil {
		return err
	}

	// This is a listing command subject to json vs jsonl rules
	cctx.Printer.StartList()
	defer cctx.Printer.EndList()

	printTableOpts := printer.StructuredOptions{
		Table: &printer.TableOptions{},
	}

	// make artificial "pages" so we get better aligned columns
	page := make([]*formattedWorkerDeploymentListEntryType, 0, 100)

	for res.HasNext() {
		entry, err := res.Next()
		if err != nil {
			return err
		}
		rc, err := formatRoutingConfig(entry.RoutingConfig)
		if err != nil {
			return err
		}
		listEntry := formattedWorkerDeploymentInfoType{
			Name:          entry.Name,
			CreateTime:    entry.CreateTime,
			RoutingConfig: rc,
		}
		if cctx.JSONOutput {
			// For JSON dump one line of JSON per deployment
			_ = cctx.Printer.PrintStructured(listEntry, printer.StructuredOptions{})
		} else {
			// For non-JSON, we are doing a table for each page
			page = append(page, &formattedWorkerDeploymentListEntryType{
				Name:                         listEntry.Name,
				CreateTime:                   listEntry.CreateTime,
				CurrentVersionDeploymentName: listEntry.RoutingConfig.CurrentVersionDeploymentName,
				CurrentVersionBuildID:        listEntry.RoutingConfig.CurrentVersionBuildID,
				RampingVersionDeploymentName: listEntry.RoutingConfig.RampingVersionDeploymentName,
				RampingVersionBuildID:        listEntry.RoutingConfig.RampingVersionBuildID,
				RampingVersionPercentage:     listEntry.RoutingConfig.RampingVersionPercentage,
			})
			if len(page) == cap(page) {
				_ = cctx.Printer.PrintStructured(page, printTableOpts)
				page = page[:0]
				printTableOpts.Table.NoHeader = true
			}
		}
	}

	if !cctx.JSONOutput {
		// Last partial page for non-JSON
		_ = cctx.Printer.PrintStructured(page, printTableOpts)
	}

	return nil
}

func (c *TemporalWorkerDeploymentManagerIdentitySetCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	token, err := c.Parent.Parent.getConflictToken(cctx, &getDeploymentConflictTokenOptions{
		safeMode:        !c.Yes,
		safeModeMessage: "ManagerIdentity",
		deploymentName:  c.DeploymentName,
	})
	if err != nil {
		return err
	}

	newManagerIdentity := c.ManagerIdentity
	if c.Self {
		newManagerIdentity = c.Parent.Parent.Parent.Identity
	}

	dHandle := cl.WorkerDeploymentClient().GetHandle(c.DeploymentName)
	resp, err := dHandle.SetManagerIdentity(cctx, client.WorkerDeploymentSetManagerIdentityOptions{
		Identity:        c.Parent.Parent.Parent.Identity,
		ConflictToken:   token,
		Self:            c.Self,
		ManagerIdentity: c.ManagerIdentity,
	})
	if err != nil {
		return fmt.Errorf("error setting the manager identity: %w", err)
	}

	cctx.Printer.Printlnf("Successfully set manager identity to '%s', was previously '%s'", newManagerIdentity, resp.PreviousManagerIdentity)
	return nil
}

func (c *TemporalWorkerDeploymentManagerIdentityUnsetCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	token, err := c.Parent.Parent.getConflictToken(cctx, &getDeploymentConflictTokenOptions{
		safeMode:        !c.Yes,
		safeModeMessage: "ManagerIdentity",
		deploymentName:  c.DeploymentName,
	})
	if err != nil {
		return err
	}

	dHandle := cl.WorkerDeploymentClient().GetHandle(c.DeploymentName)
	resp, err := dHandle.SetManagerIdentity(cctx, client.WorkerDeploymentSetManagerIdentityOptions{
		Identity:        c.Parent.Parent.Parent.Identity,
		ConflictToken:   token,
		ManagerIdentity: "",
	})
	if err != nil {
		return fmt.Errorf("error unsetting the manager identity: %w", err)
	}

	cctx.Printer.Printlnf("Successfully unset manager identity, was previously '%s'", resp.PreviousManagerIdentity)
	return nil
}

func validateAWSLambdaProviderDetails(details map[string]any, skipRoleAndExternalID bool) error {
	if _, ok := details["arn"]; !ok {
		return fmt.Errorf("missing required AWS Lambda provider detail: arn")
	}
	if skipRoleAndExternalID {
		for _, key := range []string{"role", "role_external_id"} {
			if _, ok := details[key]; ok {
				return fmt.Errorf("AWS Lambda provider detail %q must not be set when --aws-lambda-skip-role-and-external-id is passed", key)
			}
		}
		return nil
	}
	for _, key := range []string{"role", "role_external_id"} {
		if _, ok := details[key]; !ok {
			return fmt.Errorf("missing required AWS Lambda provider detail: %s", key)
		}
	}
	return nil
}

// awsLambdaProviderDetailsPayload returns the encoded Payload representing AWS
// Lambda compute provider details.
func awsLambdaProviderDetailsPayload(
	functionARN string,
	assumeRoleARN string,
	assumeRoleExternalID string,
	skipRoleAndExternalID bool,
) (*commonpb.Payload, error) {
	// Map keys from temporal-auto-scaled-workers:
	// https://github.com/temporalio/temporal-auto-scaled-workers/blob/c4a7e69b6504365d7e5326b0b8e6cd95e3293f96/wci/workflow/compute_provider/aws_lambda.go#L16-L20
	providerDetails := map[string]any{}
	if functionARN != "" {
		providerDetails["arn"] = functionARN
	}
	if assumeRoleARN != "" {
		providerDetails["role"] = assumeRoleARN
	}
	if assumeRoleExternalID != "" {
		providerDetails["role_external_id"] = assumeRoleExternalID
	}
	err := validateAWSLambdaProviderDetails(providerDetails, skipRoleAndExternalID)
	if err != nil {
		return nil, err
	}
	dc := converter.GetDefaultDataConverter()
	return dc.ToPayload(&providerDetails)
}

func validateAWSAgentcoreProviderDetails(details map[string]any, skipRoleAndExternalID bool) error {
	if v, ok := details["endpoint_arn"].(string); !ok || v == "" {
		return fmt.Errorf("missing required AWS Agentcore provider detail: endpoint_arn")
	}
	if skipRoleAndExternalID {
		for _, key := range []string{"role", "role_external_id"} {
			if _, ok := details[key]; ok {
				return fmt.Errorf("AWS Agentcore provider detail %q must not be set when --aws-agentcore-skip-role-and-external-id is passed", key)
			}
		}
		return nil
	}
	for _, key := range []string{"role", "role_external_id"} {
		if v, ok := details[key].(string); !ok || v == "" {
			return fmt.Errorf("missing required AWS Agentcore provider detail: %s", key)
		}
	}
	return nil
}

// awsAgentcoreProviderDetailsPayload validates the AWS AgentCore inputs and returns encoded payload
func awsAgentcoreProviderDetailsPayload(
	endpointARN string,
	assumeRoleARN string,
	assumeRoleExternalID string,
	skipRoleAndExternalID bool,
) (*commonpb.Payload, error) {
	providerDetails := map[string]any{}
	if endpointARN != "" {
		providerDetails["endpoint_arn"] = endpointARN
	}
	if assumeRoleARN != "" {
		providerDetails["role"] = assumeRoleARN
	}
	if assumeRoleExternalID != "" {
		providerDetails["role_external_id"] = assumeRoleExternalID
	}
	err := validateAWSAgentcoreProviderDetails(providerDetails, skipRoleAndExternalID)
	if err != nil {
		return nil, err
	}
	dc := converter.GetDefaultDataConverter()
	return dc.ToPayload(&providerDetails)
}

func validateGCPCloudRunProviderDetails(details map[string]any) error {
	for _, key := range []string{"project", "region", "worker_pool", "service_account"} {
		if v, ok := details[key].(string); !ok || v == "" {
			return fmt.Errorf("missing required GCP Cloud Run provider detail: %s", key)
		}
	}
	return nil
}

// gcpCloudRunProviderDetailsPayload returns the encoded Payload representing GCP
// Cloud Run compute provider details. All four keys are required: the first
// three name the worker-pool resource and service_account is the impersonation
// target the serverless chain depends on.
func gcpCloudRunProviderDetailsPayload(
	project string,
	region string,
	workerPool string,
	serviceAccount string,
) (*commonpb.Payload, error) {
	// Map keys from temporal-auto-scaled-workers:
	// https://github.com/temporalio/temporal-auto-scaled-workers/blob/d1390d11cb55b4450141ede559f7832e5620c1e4/wci/workflow/compute_provider/gcp_cloudrun.go#L21-L24
	providerDetails := map[string]any{
		"project":         project,
		"region":          region,
		"worker_pool":     workerPool,
		"service_account": serviceAccount,
	}
	err := validateGCPCloudRunProviderDetails(providerDetails)
	if err != nil {
		return nil, err
	}
	dc := converter.GetDefaultDataConverter()
	return dc.ToPayload(&providerDetails)
}

// ComputeConfigArgs holds ComputeConfig specific args along with helpers for distinguishing between desired compute
// provider
type ComputeConfigArgs struct {
	awsLambdaFunctionArn              string
	awsLambdaAssumeRoleArn            string
	awsLambdaAssumeRoleExternalId     string
	awsLambdaSkipRoleAndExternalId    bool
	awsAgentcoreEndpointArn           string
	awsAgentcoreAssumeRoleArn         string
	awsAgentcoreAssumeRoleExternalId  string
	awsAgentcoreSkipRoleAndExternalId bool
	gcpCloudRunProject                string
	gcpCloudRunRegion                 string
	gcpCloudRunWorkerPool             string
	gcpCloudRunServiceAccount         string
}

func (c *ComputeConfigArgs) hasAwsLambdaArgs() bool {
	return c.awsLambdaFunctionArn != "" ||
		c.awsLambdaAssumeRoleArn != "" ||
		c.awsLambdaAssumeRoleExternalId != "" ||
		c.awsLambdaSkipRoleAndExternalId
}

func (c *ComputeConfigArgs) hasAwsAgentcoreArgs() bool {
	return c.awsAgentcoreEndpointArn != "" ||
		c.awsAgentcoreAssumeRoleArn != "" ||
		c.awsAgentcoreAssumeRoleExternalId != "" ||
		c.awsAgentcoreSkipRoleAndExternalId
}

func (c *ComputeConfigArgs) hasGcpCloudRunArgs() bool {
	return c.gcpCloudRunProject != "" ||
		c.gcpCloudRunRegion != "" ||
		c.gcpCloudRunWorkerPool != "" ||
		c.gcpCloudRunServiceAccount != ""
}

// computeProviderConfig selects the single compute provider for a Worker
// Deployment Version's "default" scaling group from the command's flags. It
// enforces that flags for different providers are not mixed, then dispatches on
// the trigger flag (--aws-lambda-function-arn / --aws-agentcore-endpoint-arn /
// --gcp-cloud-run-worker-pool). Returns an empty providerType when no provider
// flags are set, leaving the "no configuration" decision to the caller.
func computeProviderConfig(c *ComputeConfigArgs) (providerType string, detailsPayload *commonpb.Payload, err error) {
	awsLambdaSet := c.hasAwsLambdaArgs()
	awsAgentcoreSet := c.hasAwsAgentcoreArgs()
	gcpSet := c.hasGcpCloudRunArgs()
	setCount := 0
	for _, set := range []bool{awsLambdaSet, awsAgentcoreSet, gcpSet} {
		if set {
			setCount++
		}
	}
	if setCount > 1 {
		return "", nil, fmt.Errorf("cannot combine --aws-lambda-*, --aws-agentcore-*, and --gcp-cloud-run-* flags; a Worker Deployment Version supports a single compute provider")
	}

	switch {
	case c.hasAwsLambdaArgs():
		p, err := awsLambdaProviderDetailsPayload(
			c.awsLambdaFunctionArn,
			c.awsLambdaAssumeRoleArn,
			c.awsLambdaAssumeRoleExternalId,
			c.awsLambdaSkipRoleAndExternalId,
		)
		return "aws-lambda", p, err
	case c.hasAwsAgentcoreArgs():
		p, err := awsAgentcoreProviderDetailsPayload(
			c.awsAgentcoreEndpointArn,
			c.awsAgentcoreAssumeRoleArn,
			c.awsAgentcoreAssumeRoleExternalId,
			c.awsAgentcoreSkipRoleAndExternalId,
		)
		return "aws-agentcore", p, err
	case c.hasGcpCloudRunArgs():
		p, err := gcpCloudRunProviderDetailsPayload(
			c.gcpCloudRunProject,
			c.gcpCloudRunRegion,
			c.gcpCloudRunWorkerPool,
			c.gcpCloudRunServiceAccount,
		)
		return "gcp-cloud-run", p, err
	default:
		return "", nil, nil
	}
}

// scalerTypeByProvider maps each compute provider to the scaling algorithm
// compatible with its launch strategy in temporal-auto-scaled-workers: aws-lambda
// and aws-agentcore are invoke-based ("no-sync"; AgentCore also sets
// invoke_per_task, see scalerDetailsForProvider); gcp-cloud-run is
// worker-set-based ("rate-based"). WCI rejects an incompatible pairing at
// CreateWorkerDeploymentVersion.
var scalerTypeByProvider = map[string]string{
	"aws-lambda":    "no-sync",
	"aws-agentcore": "no-sync",
	"gcp-cloud-run": "rate-based",
}

// scalerDetailsForProvider builds the ComputeScaler.Details payload for the
// given provider. aws-agentcore always gets {"invoke_per_task": true}, so each
// AgentCore session gets its own worker; GCP Cloud Run gets the details from
// its scaling flags; other providers get nil (WCI defaults).
func scalerDetailsForProvider(providerType string, f gcpScalerFlags) (*commonpb.Payload, error) {
	details, err := gcpCloudRunScalerDetails(providerType, f)
	if err != nil || providerType != "aws-agentcore" {
		return details, err
	}
	return converter.GetDefaultDataConverter().ToPayload(map[string]any{scalerKeyInvokePerTask: true})
}

// scalerTypeForProvider returns the scaling algorithm for the given provider,
// erroring if the provider has no explicit mapping so an unknown or newly-added
// provider fails loudly here rather than silently getting an incompatible scaler.
func scalerTypeForProvider(providerType string) (string, error) {
	if scaler, ok := scalerTypeByProvider[providerType]; ok {
		return scaler, nil
	}
	return "", fmt.Errorf("no scaler mapping for compute provider %q", providerType)
}

// gcpScalerFlags holds the GCP Cloud Run scaling flag values together with
// whether each was actually set (from cobra's Flags().Changed). Pairing each
// value with its Set bool keeps an omitted flag distinct from an explicit 0 and
// removes the positional-argument risk of passing the raw values around.
type gcpScalerFlags struct {
	min                       int
	minSet                    bool
	max                       int
	maxSet                    bool
	initial                   int
	initialSet                bool
	utilization               float32
	utilizationSet            bool
	scaleDownStabilization    time.Duration
	scaleDownStabilizationSet bool
}

func (f gcpScalerFlags) anySet() bool {
	return f.minSet || f.maxSet || f.initialSet || f.utilizationSet || f.scaleDownStabilizationSet
}

func (f gcpScalerFlags) allSet() bool {
	return f.minSet && f.maxSet && f.initialSet && f.utilizationSet && f.scaleDownStabilizationSet
}

// gcpCloudRunScalerDetails builds the ComputeScaler.Details payload from the GCP
// Cloud Run scaling flags (min/max/initial instance counts, utilization target,
// and the scale-down stabilization duration). The five form a single all-or-none group:
// setting any one requires all five. That keeps the min<=initial<=max
// relationship self-contained, always writes the full scaler config so an update
// never leaves a stale sibling behind, and avoids comparing an explicit value
// against WCI's default for an unset sibling. Returns a nil payload when nothing
// is set, leaving WCI's defaults (min 0, max 30, initial 0, utilization_target
// 0.8, no_sync_quiet_ms 90000) in effect. Every setting is GCP Cloud Run only;
// any use with another provider is rejected.
func gcpCloudRunScalerDetails(providerType string, f gcpScalerFlags) (*commonpb.Payload, error) {
	if !f.anySet() {
		return nil, nil
	}
	// These are GCP Cloud Run (rate-based) knobs only. Reject on any use with
	// another provider so the GCP-only nature is explicit, regardless of value.
	if providerType != "gcp-cloud-run" {
		return nil, fmt.Errorf("the Cloud Run scaling flags are only valid with --gcp-cloud-run-worker-pool")
	}
	if !f.allSet() {
		return nil, fmt.Errorf("--gcp-cloud-run-min-instances, --gcp-cloud-run-max-instances, --gcp-cloud-run-initial-instances, --gcp-cloud-run-utilization-target, and --gcp-cloud-run-scale-down-stabilization-duration must be set together")
	}
	if f.min < 0 {
		return nil, fmt.Errorf("--gcp-cloud-run-min-instances cannot be negative")
	}
	if f.max < 1 {
		return nil, fmt.Errorf("--gcp-cloud-run-max-instances must be at least 1")
	}
	if f.min > f.max {
		return nil, fmt.Errorf("--gcp-cloud-run-min-instances cannot exceed --gcp-cloud-run-max-instances")
	}
	if f.initial < f.min || f.initial > f.max {
		return nil, fmt.Errorf("--gcp-cloud-run-initial-instances must be between --gcp-cloud-run-min-instances and --gcp-cloud-run-max-instances")
	}
	// The (0, 1] range is intrinsic to utilization_target's meaning, not a
	// default that could drift, so mirroring the check here is safe.
	if f.utilization <= 0 || f.utilization > 1 {
		return nil, fmt.Errorf("--gcp-cloud-run-utilization-target must be greater than 0 and at most 1")
	}
	// Validate the raw duration before converting: Milliseconds() truncates
	// toward zero, which would hide a negative sub-millisecond value (turning it
	// into 0, disabling the wait) or silently round a fractional millisecond.
	if f.scaleDownStabilization < 0 {
		return nil, fmt.Errorf("--gcp-cloud-run-scale-down-stabilization-duration cannot be negative")
	}
	if f.scaleDownStabilization%time.Millisecond != 0 {
		return nil, fmt.Errorf("--gcp-cloud-run-scale-down-stabilization-duration must be a whole number of milliseconds")
	}
	details := map[string]any{
		scalerKeyMinCount:          f.min,
		scalerKeyMaxCount:          f.max,
		scalerKeyInitialCount:      f.initial,
		scalerKeyUtilizationTarget: f.utilization,
		scalerKeyNoSyncQuietMs:     f.scaleDownStabilization.Milliseconds(),
	}
	dc := converter.GetDefaultDataConverter()
	return dc.ToPayload(&details)
}

func (c *TemporalWorkerDeploymentCreateVersionCommand) gcpScalerFlags() gcpScalerFlags {
	f := c.Command.Flags()
	return gcpScalerFlags{
		min: c.GcpCloudRunMinInstances, minSet: f.Changed("gcp-cloud-run-min-instances"),
		max: c.GcpCloudRunMaxInstances, maxSet: f.Changed("gcp-cloud-run-max-instances"),
		initial: c.GcpCloudRunInitialInstances, initialSet: f.Changed("gcp-cloud-run-initial-instances"),
		utilization: c.GcpCloudRunUtilizationTarget, utilizationSet: f.Changed("gcp-cloud-run-utilization-target"),
		scaleDownStabilization: c.GcpCloudRunScaleDownStabilizationDuration.Duration(), scaleDownStabilizationSet: f.Changed("gcp-cloud-run-scale-down-stabilization-duration"),
	}
}

func (c *TemporalWorkerDeploymentCreateVersionCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	ns := c.Parent.Parent.Namespace
	buildID := c.BuildId
	identity := c.Parent.Parent.Identity
	deploymentName := c.DeploymentName
	requestID := uuid.NewString()

	providerType, detailsPayload, err := computeProviderConfig(&ComputeConfigArgs{
		awsLambdaFunctionArn:              c.AwsLambdaFunctionArn,
		awsLambdaAssumeRoleArn:            c.AwsLambdaAssumeRoleArn,
		awsLambdaAssumeRoleExternalId:     c.AwsLambdaAssumeRoleExternalId,
		awsLambdaSkipRoleAndExternalId:    c.AwsLambdaSkipRoleAndExternalId,
		awsAgentcoreEndpointArn:           c.AwsAgentcoreEndpointArn,
		awsAgentcoreAssumeRoleArn:         c.AwsAgentcoreAssumeRoleArn,
		awsAgentcoreAssumeRoleExternalId:  c.AwsAgentcoreAssumeRoleExternalId,
		awsAgentcoreSkipRoleAndExternalId: c.AwsAgentcoreSkipRoleAndExternalId,
		gcpCloudRunProject:                c.GcpCloudRunProject,
		gcpCloudRunRegion:                 c.GcpCloudRunRegion,
		gcpCloudRunWorkerPool:             c.GcpCloudRunWorkerPool,
		gcpCloudRunServiceAccount:         c.GcpCloudRunServiceAccount,
	})
	if err != nil {
		return err
	}
	if providerType == "" {
		// We do not allow creation of an "empty" WDV.
		return fmt.Errorf("missing configuration for compute provider")
	}
	scalerType, err := scalerTypeForProvider(providerType)
	if err != nil {
		return err
	}
	scalerDetails, err := scalerDetailsForProvider(providerType, c.gcpScalerFlags())
	if err != nil {
		return err
	}
	cc := &computepb.ComputeConfig{
		ScalingGroups: map[string]*computepb.ComputeConfigScalingGroup{
			"default": {
				Provider: &computepb.ComputeProvider{
					Type:    providerType,
					Details: detailsPayload,
				},
				Scaler: &computepb.ComputeScaler{
					Type:    scalerType,
					Details: scalerDetails,
				},
			},
		},
	}
	request := &workflowservice.CreateWorkerDeploymentVersionRequest{
		Namespace: ns,
		DeploymentVersion: &deployment.WorkerDeploymentVersion{
			DeploymentName: deploymentName,
			BuildId:        buildID,
		},
		Identity:      identity,
		ComputeConfig: cc,
		RequestId:     requestID,
	}

	_, err = cl.WorkflowService().CreateWorkerDeploymentVersion(cctx, request)
	if err != nil {
		return fmt.Errorf("error creating worker deployment version: %w", err)
	}

	cctx.Printer.Println("Successfully created worker deployment version")
	return nil
}

func (c *TemporalWorkerDeploymentUpdateVersionComputeConfigCommand) gcpScalerFlags() gcpScalerFlags {
	f := c.Command.Flags()
	return gcpScalerFlags{
		min: c.GcpCloudRunMinInstances, minSet: f.Changed("gcp-cloud-run-min-instances"),
		max: c.GcpCloudRunMaxInstances, maxSet: f.Changed("gcp-cloud-run-max-instances"),
		initial: c.GcpCloudRunInitialInstances, initialSet: f.Changed("gcp-cloud-run-initial-instances"),
		utilization: c.GcpCloudRunUtilizationTarget, utilizationSet: f.Changed("gcp-cloud-run-utilization-target"),
		scaleDownStabilization: c.GcpCloudRunScaleDownStabilizationDuration.Duration(), scaleDownStabilizationSet: f.Changed("gcp-cloud-run-scale-down-stabilization-duration"),
	}
}

func (c *TemporalWorkerDeploymentUpdateVersionComputeConfigCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	ns := c.Parent.Parent.Namespace
	buildID := c.BuildId
	identity := c.Parent.Parent.Identity
	deploymentName := c.DeploymentName
	requestID := uuid.NewString()

	request := &workflowservice.UpdateWorkerDeploymentVersionComputeConfigRequest{
		Namespace: ns,
		DeploymentVersion: &deployment.WorkerDeploymentVersion{
			DeploymentName: deploymentName,
			BuildId:        buildID,
		},
		Identity:  identity,
		RequestId: requestID,
	}

	computeConfigArgs := &ComputeConfigArgs{
		awsLambdaFunctionArn:              c.AwsLambdaFunctionArn,
		awsLambdaAssumeRoleArn:            c.AwsLambdaAssumeRoleArn,
		awsLambdaAssumeRoleExternalId:     c.AwsLambdaAssumeRoleExternalId,
		awsLambdaSkipRoleAndExternalId:    c.AwsLambdaSkipRoleAndExternalId,
		awsAgentcoreEndpointArn:           c.AwsAgentcoreEndpointArn,
		awsAgentcoreAssumeRoleArn:         c.AwsAgentcoreAssumeRoleArn,
		awsAgentcoreAssumeRoleExternalId:  c.AwsAgentcoreAssumeRoleExternalId,
		awsAgentcoreSkipRoleAndExternalId: c.AwsAgentcoreSkipRoleAndExternalId,
		gcpCloudRunProject:                c.GcpCloudRunProject,
		gcpCloudRunRegion:                 c.GcpCloudRunRegion,
		gcpCloudRunWorkerPool:             c.GcpCloudRunWorkerPool,
		gcpCloudRunServiceAccount:         c.GcpCloudRunServiceAccount,
	}

	if c.Remove {
		if computeConfigArgs.hasAwsLambdaArgs() || computeConfigArgs.hasAwsAgentcoreArgs() || computeConfigArgs.hasGcpCloudRunArgs() ||
			c.gcpScalerFlags().anySet() {
			return fmt.Errorf("--remove cannot be combined with --aws-lambda-*, --aws-agentcore-*, or --gcp-cloud-run-* flags")
		}
		request.RemoveComputeConfigScalingGroups = []string{"default"}
	} else {
		providerType, detailsPayload, err := computeProviderConfig(computeConfigArgs)
		if err != nil {
			return err
		}
		scalerFlags := c.gcpScalerFlags()

		var sg *computepb.ComputeConfigScalingGroup
		var updatePaths []string
		switch {
		case providerType != "":
			// Provider (re)configuration: rebuild the provider and scaler type,
			// and keep scaler.details consistent with the (possibly new) type.
			scalerType, err := scalerTypeForProvider(providerType)
			if err != nil {
				return err
			}
			scalerDetails, err := scalerDetailsForProvider(providerType, scalerFlags)
			if err != nil {
				return err
			}
			sg = &computepb.ComputeConfigScalingGroup{
				Provider: &computepb.ComputeProvider{
					Type:    providerType,
					Details: detailsPayload,
				},
				Scaler: &computepb.ComputeScaler{
					Type:    scalerType,
					Details: scalerDetails,
				},
			}
			updatePaths = []string{"provider.type", "provider.details", "scaler.type"}
			// scaler.details must stay consistent with the provider. For a
			// non-GCP provider always write them: cleared for Lambda (no-sync
			// can't carry rate-based details), {invoke_per_task: true} for
			// AgentCore. For GCP, overwrite only when new settings were
			// supplied, otherwise preserve existing ones.
			if providerType != "gcp-cloud-run" || scalerDetails != nil {
				updatePaths = append(updatePaths, "scaler.details")
			}
		case scalerFlags.anySet():
			// Scaler-only update: change scaler.details without touching the
			// provider or scaler type. Targets the version's existing GCP Cloud
			// Run scaler; the server validates against the real config.
			scalerDetails, err := gcpCloudRunScalerDetails("gcp-cloud-run", scalerFlags)
			if err != nil {
				return err
			}
			sg = &computepb.ComputeConfigScalingGroup{
				Scaler: &computepb.ComputeScaler{Details: scalerDetails},
			}
			updatePaths = []string{"scaler.details"}
		default:
			return fmt.Errorf("no compute configuration provided to update")
		}

		request.ComputeConfigScalingGroups = map[string]*computepb.ComputeConfigScalingGroupUpdate{
			"default": {
				ScalingGroup: sg,
				UpdateMask:   &fieldmaskpb.FieldMask{Paths: updatePaths},
			},
		}
	}

	_, err = cl.WorkflowService().UpdateWorkerDeploymentVersionComputeConfig(cctx, request)
	if err != nil {
		return fmt.Errorf("error updating worker deployment version compute config: %w", err)
	}

	if c.Remove {
		cctx.Printer.Println("Successfully removed worker deployment version compute config")
	} else {
		cctx.Printer.Println("Successfully updated worker deployment version compute config")
	}
	return nil
}

func (c *TemporalWorkerDeploymentDeleteVersionCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	dHandle := cl.WorkerDeploymentClient().GetHandle(c.DeploymentName)
	_, err = dHandle.DeleteVersion(cctx, client.WorkerDeploymentDeleteVersionOptions{
		BuildID:      c.BuildId,
		SkipDrainage: c.SkipDrainage,
		Identity:     c.Parent.Parent.Identity,
	})
	if err != nil {
		return fmt.Errorf("error deleting worker deployment version: %w", err)
	}

	cctx.Printer.Println("Successfully deleted worker deployment version")
	return nil
}

func (c *TemporalWorkerDeploymentDescribeVersionCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	// Use raw gRPC instead of SDK's DeploymentClient to avoid circular dependency
	// with SDK release that exposes TaskQueuesInfos in DescribeVersionResponse
	resp, err := cl.WorkflowService().DescribeWorkerDeploymentVersion(cctx, &workflowservice.DescribeWorkerDeploymentVersionRequest{
		Namespace: c.Parent.Parent.Namespace,
		DeploymentVersion: &deploymentpb.WorkerDeploymentVersion{
			DeploymentName: c.DeploymentName,
			BuildId:        c.BuildId,
		},
		ReportTaskQueueStats: c.ReportTaskQueueStats,
	})
	if err != nil {
		return fmt.Errorf("error describing worker deployment version: %w", err)
	}

	err = printWorkerDeploymentVersionInfoProto(cctx, resp.GetWorkerDeploymentVersionInfo(), resp.GetVersionTaskQueues(), "Worker Deployment Version:", printVersionInfoOptions{
		showStats: c.ReportTaskQueueStats,
	})
	if err != nil {
		return err
	}

	return nil
}

func (c *TemporalWorkerDeploymentSetCurrentVersionCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	if c.BuildId != "" && c.Unversioned {
		return fmt.Errorf("specify either --build-id or --unversioned, not both")
	}

	token, err := c.Parent.getConflictToken(cctx, &getDeploymentConflictTokenOptions{
		safeMode:        !c.Yes,
		safeModeMessage: "Current",
		deploymentName:  c.DeploymentName,
	})
	if err != nil && !(errors.As(err, new(*serviceerror.NotFound)) && c.AllowNoPollers) {
		return err
	}

	dHandle := cl.WorkerDeploymentClient().GetHandle(c.DeploymentName)
	_, err = dHandle.SetCurrentVersion(cctx, client.WorkerDeploymentSetCurrentVersionOptions{
		BuildID:                 c.BuildId,
		Identity:                c.Parent.Parent.Identity,
		IgnoreMissingTaskQueues: c.IgnoreMissingTaskQueues,
		AllowNoPollers:          c.AllowNoPollers,
		ConflictToken:           token,
	})
	if err != nil {
		return fmt.Errorf("error setting the current worker deployment version: %w", err)
	}

	cctx.Printer.Println("Successfully set the current worker deployment version")
	return nil
}

func (c *TemporalWorkerDeploymentSetRampingVersionCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	token, err := c.Parent.getConflictToken(cctx, &getDeploymentConflictTokenOptions{
		safeMode:        !c.Yes,
		safeModeMessage: "Ramping",
		deploymentName:  c.DeploymentName,
	})
	if err != nil && !(errors.As(err, new(*serviceerror.NotFound)) && c.AllowNoPollers) {
		return err
	}

	percentage := c.Percentage
	if c.Delete {
		percentage = 0.0
	}

	dHandle := cl.WorkerDeploymentClient().GetHandle(c.DeploymentName)
	_, err = dHandle.SetRampingVersion(cctx, client.WorkerDeploymentSetRampingVersionOptions{
		BuildID:                 c.BuildId,
		Percentage:              percentage,
		ConflictToken:           token,
		Identity:                c.Parent.Parent.Identity,
		IgnoreMissingTaskQueues: c.IgnoreMissingTaskQueues,
		AllowNoPollers:          c.AllowNoPollers,
	})
	if err != nil {
		return fmt.Errorf("error  setting the ramping worker deployment version: %w", err)
	}

	cctx.Printer.Println("Successfully set the ramping worker deployment version")
	return nil
}

func (c *TemporalWorkerDeploymentUpdateVersionMetadataCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	metadata, err := stringKeysJSONValues(c.Metadata, false)
	if err != nil {
		return fmt.Errorf("invalid metadata values: %w", err)
	}

	dHandle := cl.WorkerDeploymentClient().GetHandle(c.DeploymentName)
	response, err := dHandle.UpdateVersionMetadata(cctx, client.WorkerDeploymentUpdateVersionMetadataOptions{
		Version: worker.WorkerDeploymentVersion{
			BuildID:        c.BuildId,
			DeploymentName: c.DeploymentName,
		},
		MetadataUpdate: client.WorkerDeploymentMetadataUpdate{
			UpsertEntries: metadata,
			RemoveEntries: c.RemoveEntries,
		},
	})

	if err != nil {
		return err
	}

	cctx.Printer.Println(color.MagentaString("Metadata:"))
	printMe := struct {
		Metadata map[string]*common.Payload `cli:",cardOmitEmpty"`
	}{
		Metadata: response.Metadata,
	}

	err = cctx.Printer.PrintStructured(printMe, printer.StructuredOptions{})
	if err != nil {
		return fmt.Errorf("displaying metadata failed: %w", err)
	}

	cctx.Printer.Println("Successfully updating metadata for worker deployment version")

	return nil
}
