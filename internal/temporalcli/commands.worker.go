package temporalcli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/temporalio/cli/internal/printer"
	deploymentpb "go.temporal.io/api/deployment/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	sessionpb "go.temporal.io/api/session/v1"
	workerpb "go.temporal.io/api/worker/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/protobuf/types/known/durationpb"
)

type workerListRow struct {
	WorkerInstanceKey string
	Status            string
	TaskQueue         string
	WorkerIdentity    string
	HostName          string
	Deployment        string
	HeartbeatTime     time.Time
	Elapsed           string
}

type workerDeploymentVersionRef struct {
	DeploymentName string
	BuildId        string
}

type workerHostInfo struct {
	HostName            string
	ProcessId           string
	WorkerGroupingKey   string
	CurrentHostCPUUsage float32
	CurrentHostMemUsage float32
}

type workerSlotsInfo struct {
	CurrentAvailableSlots      int32
	CurrentUsedSlots           int32
	SlotSupplierKind           string
	TotalProcessedTasks        int32
	TotalFailedTasks           int32
	LastIntervalProcessedTasks int32
	LastIntervalFailureTasks   int32
}

type workerPollerInfo struct {
	CurrentPollers         int32
	LastSuccessfulPollTime time.Time
	IsAutoscaling          bool
}

type pluginInfo struct {
	Name    string
	Version string
}

type workerDescribeDetail struct {
	WorkerInstanceKey          string
	WorkerIdentity             string
	Status                     string
	TaskQueue                  string
	DeploymentVersion          *workerDeploymentVersionRef `cli:",cardOmitEmpty"`
	SdkName                    string
	SdkVersion                 string
	StartTime                  time.Time
	HeartbeatTime              time.Time
	ElapsedSinceLastHeartbeat  string
	HostInfo                   *workerHostInfo
	WorkflowTaskSlotsInfo      *workerSlotsInfo  `cli:",cardOmitEmpty"`
	ActivityTaskSlotsInfo      *workerSlotsInfo  `cli:",cardOmitEmpty"`
	NexusTaskSlotsInfo         *workerSlotsInfo  `cli:",cardOmitEmpty"`
	LocalActivityTaskSlotsInfo *workerSlotsInfo  `cli:",cardOmitEmpty"`
	WorkflowPollerInfo         *workerPollerInfo `cli:",cardOmitEmpty"`
	WorkflowStickyPollerInfo   *workerPollerInfo `cli:",cardOmitEmpty"`
	ActivityPollerInfo         *workerPollerInfo `cli:",cardOmitEmpty"`
	NexusPollerInfo            *workerPollerInfo `cli:",cardOmitEmpty"`
	TotalStickyCacheHit        int32
	TotalStickyCacheMiss       int32
	CurrentStickyCacheSize     int32
	Plugins                    []pluginInfo `cli:",cardOmitEmpty"`
}

const workerDrainWarning = `The server does not list this Worker. That is expected for a dead Worker, but a
mistyped key looks the same. Draining moves every Workflow with a Task waiting
for this Worker to other Workers.`

func (c *TemporalWorkerCountCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	resp, err := cl.WorkflowService().CountWorkers(cctx, &workflowservice.CountWorkersRequest{
		Namespace:            c.Parent.Namespace,
		Query:                c.Query,
		IncludeSystemWorkers: c.IncludeSystemWorkers,
	})
	if err != nil {
		return err
	}

	if cctx.JSONOutput {
		return cctx.Printer.PrintStructured(resp, printer.StructuredOptions{})
	}

	cctx.Printer.Printlnf("%v", resp.Count)
	return nil
}

func (c *TemporalWorkerDescribeCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	resp, err := cl.WorkflowService().DescribeWorker(cctx, &workflowservice.DescribeWorkerRequest{
		Namespace:         c.Parent.Namespace,
		WorkerInstanceKey: c.WorkerInstanceKey,
	})
	if err != nil {
		return err
	}

	if cctx.JSONOutput {
		return cctx.Printer.PrintStructured(resp.GetWorkerInfo(), printer.StructuredOptions{})
	}

	info := resp.GetWorkerInfo()
	if info == nil {
		return fmt.Errorf("worker info not found in response")
	}

	hb := info.GetWorkerHeartbeat()
	if hb == nil {
		return fmt.Errorf("worker heartbeat not found in response")
	}

	formatted := formatWorkerDescribeDetail(hb)
	return cctx.Printer.PrintStructured(formatted, printer.StructuredOptions{})
}

func (c *TemporalWorkerDrainCommand) run(cctx *CommandContext, args []string) error {
	// The flag is required, but an unset shell variable still passes an empty value, which the server would not drain.
	if c.WorkerInstanceKey == "" {
		return fmt.Errorf("worker instance key must not be empty")
	}

	cl, err := dialClient(cctx, &c.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	resp, err := cl.WorkflowService().DescribeWorker(cctx, &workflowservice.DescribeWorkerRequest{
		Namespace:         c.Parent.Namespace,
		WorkerInstanceKey: c.WorkerInstanceKey,
	})
	if err == nil {
		return workerStillListedError(c.WorkerInstanceKey, resp.GetWorkerInfo().GetWorkerHeartbeat())
	}
	// The server reports the namespace as not found when no Worker there has sent a heartbeat since the server
	// restarted. If the namespace really does not exist, the shutdown below fails.
	var notFound *serviceerror.NotFound
	var namespaceNotFound *serviceerror.NamespaceNotFound
	if !errors.As(err, &notFound) && !errors.As(err, &namespaceNotFound) {
		return fmt.Errorf("unable to check whether worker is still alive: %w", err)
	}

	fmt.Fprintln(cctx.Options.Stderr, workerDrainWarning)
	yes, err := cctx.promptYes(fmt.Sprintf("Drain Worker %q? y/N", c.WorkerInstanceKey), c.Yes)
	if err != nil {
		return err
	}
	if !yes {
		return fmt.Errorf("user denied confirmation")
	}

	// The server drains a multi-session Worker's queues when that Worker shuts down, so send the shutdown that the dead
	// Worker never sent. The heartbeat says only what the server needs to start the drain.
	_, err = cl.WorkflowService().ShutdownWorker(cctx, &workflowservice.ShutdownWorkerRequest{
		Namespace:         c.Parent.Namespace,
		Identity:          c.Parent.Identity,
		Reason:            "temporal worker drain",
		WorkerInstanceKey: c.WorkerInstanceKey,
		// A multi-session Worker's sticky queue is named after its instance key.
		StickyTaskQueue: c.WorkerInstanceKey,
		WorkerHeartbeat: &workerpb.WorkerHeartbeat{
			WorkerInstanceKey: c.WorkerInstanceKey,
			Status:            enumspb.WORKER_STATUS_SHUTDOWN,
			SessionOptions: &sessionpb.WorkerSessionOptions{
				Admission: &sessionpb.WorkerSessionOptions_MultiSession{MultiSession: &sessionpb.MultiSessionOptions{}},
			},
		},
	})
	if err != nil {
		return fmt.Errorf("unable to drain worker: %w", err)
	}

	// The server drains in the background and does not report when it is done.
	if cctx.JSONOutput {
		return cctx.Printer.PrintStructured(struct {
			WorkerInstanceKey string `json:"workerInstanceKey"`
			Status            string `json:"status"`
		}{
			WorkerInstanceKey: c.WorkerInstanceKey,
			Status:            "DRAIN_REQUESTED",
		}, printer.StructuredOptions{})
	}
	cctx.Printer.Println("Drain requested. If a Workflow is still stuck in a few minutes, run this command again.")
	cctx.Printer.Println("If that does not help, the Workflow is probably stuck for another reason.")
	return nil
}

// workerStillListedError explains why a Worker that the server still lists is not drained. The server lists a Worker
// until its heartbeats expire, so the Worker can be running or can have just died.
func workerStillListedError(workerInstanceKey string, hb *workerpb.WorkerHeartbeat) error {
	lastHeartbeat := "unknown"
	if t := hb.GetHeartbeatTime(); t != nil {
		lastHeartbeat = t.AsTime().Format(time.RFC3339)
	}
	return fmt.Errorf(`worker %s was not drained: the server still lists it as alive

  Last heartbeat: %s
  Task Queue:     %s

Only a Worker that the server no longer lists can be drained.

- If this Worker is running, a drain is not the fix. The Workflow is stuck for
  another reason. Start with "temporal workflow describe".
- If this Worker just died, wait a few minutes for its heartbeats to expire. The
  server then drains it on its own. If the Workflow is still stuck after that,
  run this command again`, workerInstanceKey, lastHeartbeat, hb.GetTaskQueue())
}

func (c *TemporalWorkerListCommand) run(cctx *CommandContext, args []string) error {
	cl, err := dialClient(cctx, &c.Parent.ClientOptions)
	if err != nil {
		return err
	}
	defer cl.Close()

	svc := cl.WorkflowService()

	limit := c.Limit

	cctx.Printer.StartList()
	defer cctx.Printer.EndList()

	printOpts := printer.StructuredOptions{Table: &printer.TableOptions{}}
	page := make([]*workerListRow, 0, 100)
	printed := 0
	var token []byte

	for {
		req := &workflowservice.ListWorkersRequest{
			Namespace:            c.Parent.Namespace,
			NextPageToken:        token,
			Query:                c.Query,
			IncludeSystemWorkers: c.IncludeSystemWorkers,
		}

		resp, err := svc.ListWorkers(cctx, req)
		if err != nil {
			return err
		}

		workers := workerListFromResponse(resp)
		if cctx.JSONOutput {
			for _, info := range workers {
				if limit > 0 && printed >= limit {
					break
				}
				if info == nil {
					continue
				}
				if err := cctx.Printer.PrintStructured(info, printer.StructuredOptions{}); err != nil {
					return err
				}
				printed++
			}
		} else {
			for _, info := range workers {
				if limit > 0 && printed >= limit {
					break
				}
				if info == nil {
					continue
				}
				hb := info.GetWorkerHeartbeat()
				if hb == nil {
					continue
				}
				row := formatWorkerListRow(hb)
				page = append(page, &row)
				printed++
				if len(page) == cap(page) {
					if err := cctx.Printer.PrintStructured(page, printOpts); err != nil {
						return err
					}
					page = page[:0]
					printOpts.Table.NoHeader = true
				}
			}
		}

		if limit > 0 && printed >= limit {
			break
		}

		token = resp.GetNextPageToken()
		if len(token) == 0 {
			break
		}
	}

	if !cctx.JSONOutput {
		if err := cctx.Printer.PrintStructured(page, printOpts); err != nil {
			return err
		}
	}

	return nil
}

// workerListFromResponse converts Workers to the CLI's existing list output format.
// If Workers has no entries, it returns WorkersInfo directly for older servers.
func workerListFromResponse(resp *workflowservice.ListWorkersResponse) []*workerpb.WorkerInfo {
	summaries := resp.GetWorkers()
	if len(summaries) == 0 {
		return resp.GetWorkersInfo()
	}

	workers := make([]*workerpb.WorkerInfo, 0, len(summaries))
	for _, summary := range summaries {
		if summary == nil {
			continue
		}
		// Keep the existing workerHeartbeat wrapper in JSON output.
		heartbeat := &workerpb.WorkerHeartbeat{
			WorkerInstanceKey: summary.GetWorkerInstanceKey(),
			WorkerIdentity:    summary.GetWorkerIdentity(),
			TaskQueue:         summary.GetTaskQueue(),
			DeploymentVersion: summary.GetDeploymentVersion(),
			SdkName:           summary.GetSdkName(),
			SdkVersion:        summary.GetSdkVersion(),
			Status:            summary.GetStatus(),
			StartTime:         summary.GetStartTime(),
			Plugins:           summary.GetPlugins(),
			Drivers:           summary.GetDrivers(),
		}
		if summary.GetHostName() != "" || summary.GetWorkerGroupingKey() != "" || summary.GetProcessId() != "" {
			heartbeat.HostInfo = &workerpb.WorkerHostInfo{
				HostName:          summary.GetHostName(),
				WorkerGroupingKey: summary.GetWorkerGroupingKey(),
				ProcessId:         summary.GetProcessId(),
			}
		}
		workers = append(workers, &workerpb.WorkerInfo{WorkerHeartbeat: heartbeat})
	}
	return workers
}

func formatWorkerListRow(hb *workerpb.WorkerHeartbeat) workerListRow {
	if hb == nil {
		return workerListRow{}
	}

	row := workerListRow{
		WorkerInstanceKey: hb.GetWorkerInstanceKey(),
		Status:            workerStatusToString(hb.GetStatus()),
		TaskQueue:         hb.GetTaskQueue(),
		WorkerIdentity:    hb.GetWorkerIdentity(),
		HeartbeatTime:     timestampToTime(hb.GetHeartbeatTime()),
		Elapsed:           durationToString(hb.GetElapsedSinceLastHeartbeat()),
	}

	if host := hb.GetHostInfo(); host != nil {
		row.HostName = host.GetHostName()
	}
	if dv := hb.GetDeploymentVersion(); dv != nil {
		row.Deployment = formatDeploymentVersion(dv)
	}

	return row
}

func formatWorkerDescribeDetail(hb *workerpb.WorkerHeartbeat) workerDescribeDetail {
	if hb == nil {
		return workerDescribeDetail{}
	}

	detail := workerDescribeDetail{
		WorkerInstanceKey:          hb.GetWorkerInstanceKey(),
		WorkerIdentity:             hb.GetWorkerIdentity(),
		Status:                     workerStatusToString(hb.GetStatus()),
		TaskQueue:                  hb.GetTaskQueue(),
		SdkName:                    hb.GetSdkName(),
		SdkVersion:                 hb.GetSdkVersion(),
		StartTime:                  timestampToTime(hb.GetStartTime()),
		HeartbeatTime:              timestampToTime(hb.GetHeartbeatTime()),
		ElapsedSinceLastHeartbeat:  durationToString(hb.GetElapsedSinceLastHeartbeat()),
		HostInfo:                   formatWorkerHostInfo(hb.GetHostInfo()),
		WorkflowTaskSlotsInfo:      formatWorkerSlots(hb.GetWorkflowTaskSlotsInfo()),
		ActivityTaskSlotsInfo:      formatWorkerSlots(hb.GetActivityTaskSlotsInfo()),
		NexusTaskSlotsInfo:         formatWorkerSlots(hb.GetNexusTaskSlotsInfo()),
		LocalActivityTaskSlotsInfo: formatWorkerSlots(hb.GetLocalActivitySlotsInfo()),
		WorkflowPollerInfo:         formatWorkerPoller(hb.GetWorkflowPollerInfo()),
		WorkflowStickyPollerInfo:   formatWorkerPoller(hb.GetWorkflowStickyPollerInfo()),
		ActivityPollerInfo:         formatWorkerPoller(hb.GetActivityPollerInfo()),
		NexusPollerInfo:            formatWorkerPoller(hb.GetNexusPollerInfo()),
		TotalStickyCacheHit:        hb.GetTotalStickyCacheHit(),
		TotalStickyCacheMiss:       hb.GetTotalStickyCacheMiss(),
		CurrentStickyCacheSize:     hb.GetCurrentStickyCacheSize(),
		Plugins:                    formatPlugins(hb.GetPlugins()),
	}

	if dv := hb.GetDeploymentVersion(); dv != nil {
		if dv.GetDeploymentName() != "" || dv.GetBuildId() != "" {
			detail.DeploymentVersion = &workerDeploymentVersionRef{
				DeploymentName: dv.GetDeploymentName(),
				BuildId:        dv.GetBuildId(),
			}
		}
	}

	return detail
}

func workerStatusToString(status enumspb.WorkerStatus) string {
	statusStr := status.String()
	statusStr = strings.TrimPrefix(statusStr, "WORKER_STATUS_")
	if statusStr == "" {
		return "unspecified"
	}
	return statusStr
}

func formatDeploymentVersion(dv *deploymentpb.WorkerDeploymentVersion) string {
	if dv == nil {
		return ""
	}
	depName := dv.GetDeploymentName()
	buildID := dv.GetBuildId()
	switch {
	case depName != "" && buildID != "":
		return depName + "@" + buildID
	case depName != "":
		return depName
	case buildID != "":
		return buildID
	default:
		return ""
	}
}

func formatWorkerHostInfo(info *workerpb.WorkerHostInfo) *workerHostInfo {
	if info == nil {
		return nil
	}
	formatted := &workerHostInfo{
		HostName:            info.GetHostName(),
		ProcessId:           info.GetProcessId(),
		WorkerGroupingKey:   info.GetWorkerGroupingKey(),
		CurrentHostCPUUsage: info.GetCurrentHostCpuUsage(),
		CurrentHostMemUsage: info.GetCurrentHostMemUsage(),
	}
	if formatted.HostName == "" && formatted.ProcessId == "" && formatted.WorkerGroupingKey == "" &&
		formatted.CurrentHostCPUUsage == 0 && formatted.CurrentHostMemUsage == 0 {
		return nil
	}
	return formatted
}

func formatWorkerSlots(info *workerpb.WorkerSlotsInfo) *workerSlotsInfo {
	if info == nil {
		return nil
	}
	formatted := &workerSlotsInfo{
		CurrentAvailableSlots:      info.GetCurrentAvailableSlots(),
		CurrentUsedSlots:           info.GetCurrentUsedSlots(),
		SlotSupplierKind:           info.GetSlotSupplierKind(),
		TotalProcessedTasks:        info.GetTotalProcessedTasks(),
		TotalFailedTasks:           info.GetTotalFailedTasks(),
		LastIntervalProcessedTasks: info.GetLastIntervalProcessedTasks(),
		LastIntervalFailureTasks:   info.GetLastIntervalFailureTasks(),
	}
	if formatted.CurrentAvailableSlots == 0 && formatted.CurrentUsedSlots == 0 && formatted.SlotSupplierKind == "Fixed" &&
		formatted.TotalProcessedTasks == 0 && formatted.TotalFailedTasks == 0 &&
		formatted.LastIntervalProcessedTasks == 0 && formatted.LastIntervalFailureTasks == 0 {
		return nil
	}
	return formatted
}

func formatWorkerPoller(info *workerpb.WorkerPollerInfo) *workerPollerInfo {
	if info == nil {
		return nil
	}
	formatted := &workerPollerInfo{
		CurrentPollers:         info.GetCurrentPollers(),
		LastSuccessfulPollTime: timestampToTime(info.GetLastSuccessfulPollTime()),
		IsAutoscaling:          info.GetIsAutoscaling(),
	}
	if formatted.CurrentPollers == 0 && formatted.LastSuccessfulPollTime.IsZero() && !formatted.IsAutoscaling {
		return nil
	}
	return formatted
}

func formatPlugins(plugins []*workerpb.PluginInfo) []pluginInfo {
	if len(plugins) == 0 {
		return nil
	}
	formatted := make([]pluginInfo, 0, len(plugins))
	for _, plugin := range plugins {
		if plugin == nil {
			continue
		}
		formatted = append(formatted, pluginInfo{
			Name:    plugin.GetName(),
			Version: plugin.GetVersion(),
		})
	}
	if len(formatted) == 0 {
		return nil
	}
	return formatted
}

func durationToString(d *durationpb.Duration) string {
	if d == nil {
		return ""
	}
	return d.AsDuration().String()
}
