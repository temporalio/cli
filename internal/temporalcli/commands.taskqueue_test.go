package temporalcli_test

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/temporalio/cli/internal/temporalcli"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

type statsRowType struct {
	BuildID                 string  `json:"buildId"`
	TaskQueueType           string  `json:"taskQueueType"`
	ApproximateBacklogCount int64   `json:"approximateBacklogCount"`
	ApproximateBacklogAge   string  `json:"approximateBacklogAge"`
	BacklogIncreaseRate     float32 `json:"backlogIncreaseRate"`
	TasksAddRate            float32 `json:"tasksAddRate"`
	TasksDispatchRate       float32 `json:"tasksDispatchRate"`
}

type taskQueueStatsType struct {
	Stats []statsRowType `json:"stats"`
}

func (s *SharedServerSuite) TestTaskQueue_Describe_PriorityStats() {
	taskQueue := "priority-stats-" + uuid.NewString()
	res := s.Execute(
		"workflow", "start",
		"--address", s.Address(),
		"--task-queue", taskQueue,
		"--type", "DevWorkflow",
		"--workflow-id", uuid.NewString(),
		"--priority-key", "1",
	)
	s.NoError(res.Err)

	s.Eventually(func() bool {
		resp, err := s.Client.WorkflowService().DescribeTaskQueue(s.Context, &workflowservice.DescribeTaskQueueRequest{
			Namespace:     "default",
			TaskQueue:     &taskqueue.TaskQueue{Name: taskQueue},
			TaskQueueType: enums.TASK_QUEUE_TYPE_WORKFLOW,
			ReportStats:   true,
		})
		return err == nil && resp.GetStatsByPriorityKey()[1].GetApproximateBacklogCount() == 1
	}, 5*time.Second, 100*time.Millisecond)

	res = s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--task-queue", taskQueue,
		"--report-priority-stats",
		"--task-queue-type", "workflow",
	)
	s.NoError(res.Err)
	s.Contains(res.Stdout.String(), "Task Queue Statistics by Priority (all build IDs):")
	s.ContainsOnSameLine(res.Stdout.String(), "workflow", "1", "1")

	res = s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--task-queue", taskQueue,
		"--report-priority-stats",
		"--task-queue-type", "workflow",
		"-o", "json",
	)
	s.NoError(res.Err)
	var jsonOut struct {
		StatsByPriority []struct {
			TaskQueueType           string `json:"taskQueueType"`
			PriorityKey             int32  `json:"priorityKey"`
			ApproximateBacklogCount int64  `json:"approximateBacklogCount"`
			ApproximateBacklogAge   string `json:"approximateBacklogAge"`
		} `json:"statsByPriority"`
	}
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Len(jsonOut.StatsByPriority, 2)
	s.Equal("workflow", jsonOut.StatsByPriority[0].TaskQueueType)
	s.Equal(int32(1), jsonOut.StatsByPriority[0].PriorityKey)
	s.Equal(int64(1), jsonOut.StatsByPriority[0].ApproximateBacklogCount)
	s.NotEmpty(jsonOut.StatsByPriority[0].ApproximateBacklogAge)
	// With the default five priority levels, the server also returns its empty
	// default-priority bucket (key 3).
	s.Equal("workflow", jsonOut.StatsByPriority[1].TaskQueueType)
	s.Equal(int32(3), jsonOut.StatsByPriority[1].PriorityKey)
	s.Equal(int64(0), jsonOut.StatsByPriority[1].ApproximateBacklogCount)
	s.Equal("0s", jsonOut.StatsByPriority[1].ApproximateBacklogAge)

	// Nexus tasks have no priority keys, even when the type is selected.
	res = s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--task-queue", taskQueue,
		"--report-priority-stats",
		"--task-queue-type", "nexus",
		"-o", "json",
	)
	s.NoError(res.Err)
	var nexusOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &nexusOut))
	s.NotContains(nexusOut, "statsByPriority")
}

func (s *SharedServerSuite) TestTaskQueue_Describe_Task_Queue_Stats_Empty() {
	// text
	res := s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)
	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "workflow", "0", "0s", "0", "0", "0")
	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "activity", "0", "0s", "0", "0", "0")

	// json
	res = s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue,
		"-o", "json",
	)
	s.NoError(res.Err)

	var jsonOut taskQueueStatsType
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	nullStatsRowType := statsRowType{
		BuildID:                 "UNVERSIONED",
		ApproximateBacklogCount: 0,
		ApproximateBacklogAge:   "0s",
		BacklogIncreaseRate:     0,
		TasksAddRate:            0,
		TasksDispatchRate:       0,
	}
	for _, statsRow := range jsonOut.Stats {
		nullStatsRowType.TaskQueueType = statsRow.TaskQueueType
		s.Equal(nullStatsRowType, statsRow)
	}
}

func (s *SharedServerSuite) TestTaskQueue_Describe_Task_Queue_Stats_NonEmpty() {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, input any) (any, error) {
		return map[string]string{"foo": "bar"}, nil
	})

	// starting a new workflow execution
	res := s.Execute(
		"workflow", "start",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue,
		"--type", "DevWorkflow",
		"--workflow-id", "my-id1",
	)
	s.NoError(res.Err)

	result := s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(result.Err)
	out := result.Stdout.String()
	tqMetricsValidator := true
	s.EventuallyWithT(func(collect *assert.CollectT) {
		lines := strings.Split(out, "\n")
		tqStat := false
		for _, line := range lines {
			// Separating Task Queue Statistics output from Pollers output since they are similar
			if strings.Contains(line, "Task Queue Statistics:") {
				tqStat = true
				continue
			} else {
				tqStat = false
			}

			if tqStat {
				fields := strings.Fields(line)
				if len(fields) < 7 {
					// lesser fields than expected in the output, skip this line
					continue
				}

				tqType := fields[1]
				if tqType == "activity" {
					// all metrics should be 0
					for _, metric := range fields[2:] {
						if metric != "0" && metric != "0s" {
							tqMetricsValidator = false
						}
					}
				} else if tqType == "workflow" {
					backlogIncreaseRate := fields[4]
					tasksAddRate := fields[5]
					tasksDispatchRate := fields[6]
					if tasksAddRate == "0" && tasksDispatchRate == "0" && backlogIncreaseRate == "0" {
						// instead of checking each individual attribute, the following check has been added since:

						// 1. backlogIncreaseRate can be 0 when tasksAddRate and tasksDispatchRate is the same
						// 2. tasksDispatchRate can be 0

						// however, there won't be a case when all three of these metrics in this test have the null value
						tqMetricsValidator = false
					}
				}
			}
		}
		assert.True(collect, tqMetricsValidator, "expected 'tqMetricsValidator' to be true")
	}, time.Second*5, time.Millisecond*200)

	// json
	res = s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue,
		"-o", "json",
	)
	s.NoError(res.Err)

	var jsonOut taskQueueStatsType
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	nullStatsRow := statsRowType{
		BuildID:                 "UNVERSIONED",
		TaskQueueType:           "activity",
		ApproximateBacklogCount: 0,
		ApproximateBacklogAge:   "0s",
		BacklogIncreaseRate:     0,
		TasksAddRate:            0,
		TasksDispatchRate:       0,
	}

	// The workflow queue should have non-zero task queue statistics
	if jsonOut.Stats[0].TaskQueueType == "workflow" {
		s.NotEqual(nullStatsRow, jsonOut.Stats[0])
		s.Equal(nullStatsRow, jsonOut.Stats[1])
	} else {
		s.NotEqual(nullStatsRow, jsonOut.Stats[1])
		s.Equal(nullStatsRow, jsonOut.Stats[0])
	}
}

func (s *SharedServerSuite) TestTaskQueue_Describe_Simple() {
	type reachabilityRowType struct {
		BuildID      string `json:"buildId"`
		Reachability string `json:"reachability"`
	}

	type pollerRowType struct {
		BuildID        string    `json:"buildId"`
		TaskQueueType  string    `json:"taskQueueType"`
		Identity       string    `json:"identity"`
		LastAccessTime time.Time `json:"-"`
		RatePerSecond  float64   `json:"ratePerSecond"`
	}

	type taskQueueDescriptionType struct {
		Reachability []reachabilityRowType `json:"reachability"`
		Pollers      []pollerRowType       `json:"pollers"`
	}

	// Wait until the poller appears
	s.Eventually(func() bool {
		desc, err := s.Client.DescribeTaskQueue(s.Context, s.Worker().Options.TaskQueue, enums.TASK_QUEUE_TYPE_WORKFLOW)
		s.NoError(err)
		for _, poller := range desc.Pollers {
			if poller.Identity == s.DevServer.Options.ClientOptions.Identity {
				return true
			}
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Worker never appeared")

	// Text

	// No task reachability info
	res := s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--disable-stats",
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)

	s.NotContains(res.Stdout.String(), "reachable")
	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "workflow", s.DevServer.Options.ClientOptions.Identity, "now", "100000")
	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "activity", s.DevServer.Options.ClientOptions.Identity, "now", "100000")

	// With task reachability info
	res = s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--report-reachability",
		"--disable-stats",
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)

	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "reachable")
	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "workflow", s.DevServer.Options.ClientOptions.Identity, "now", "100000")
	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "activity", s.DevServer.Options.ClientOptions.Identity, "now", "100000")

	// json
	res = s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--report-reachability",
		"--disable-stats",
		"--task-queue", s.Worker().Options.TaskQueue,
		"-o", "json",
	)
	s.NoError(res.Err)

	var jsonOut taskQueueDescriptionType
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Equal([]reachabilityRowType{
		{
			BuildID:      "UNVERSIONED",
			Reachability: "reachable",
		},
	}, jsonOut.Reachability)
	// The number of pollers can change
	s.Equal(pollerRowType{
		BuildID: "UNVERSIONED",
		// ordering of workflow/activity pollers is random
		TaskQueueType: jsonOut.Pollers[0].TaskQueueType,
		Identity:      s.DevServer.Options.ClientOptions.Identity,
		RatePerSecond: 100000,
	}, jsonOut.Pollers[0])

	// Adding a default build ID
	res = s.Execute(
		"task-queue", "versioning", "insert-assignment-rule",
		"--build-id", "id1",
		"-y",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)

	// Text
	res = s.Execute(
		"task-queue", "describe",
		"--address", s.Address(),
		"--report-reachability",
		"--disable-stats",
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)
	s.ContainsOnSameLine(res.Stdout.String(), "id1", "reachable")
	// No pollers on id1
	s.NotContains(res.Stdout.String(), "now")

	res = s.Execute(
		"task-queue", "describe",
		"--select-unversioned",
		"--address", s.Address(),
		"--report-reachability",
		"--disable-stats",
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)

	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "unreachable")
	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "workflow", s.DevServer.Options.ClientOptions.Identity, "now", "100000")
	s.ContainsOnSameLine(res.Stdout.String(), "UNVERSIONED", "activity", s.DevServer.Options.ClientOptions.Identity, "now", "100000")

	res = s.Execute(
		"task-queue", "describe",
		"--select-build-id", "id2",
		"--address", s.Address(),
		"--report-reachability",
		"--disable-stats",
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)

	s.ContainsOnSameLine(res.Stdout.String(), "id2", "unreachable")
	// No pollers on id2
	s.NotContains(res.Stdout.String(), "now")

	res = s.Execute(
		"task-queue", "describe",
		"--select-all-active",
		"--address", s.Address(),
		"--report-reachability",
		"--disable-stats",
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)
	s.NotContains(res.Stdout.String(), "now")
}

func (s *SharedServerSuite) TestTaskQueue_Describe_Simple_Legacy() {
	// Wait until the poller appears
	s.Eventually(func() bool {
		desc, err := s.Client.DescribeTaskQueue(s.Context, s.Worker().Options.TaskQueue, enums.TASK_QUEUE_TYPE_WORKFLOW)
		s.NoError(err)
		for _, poller := range desc.Pollers {
			if poller.Identity == s.DevServer.Options.ClientOptions.Identity {
				return true
			}
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Worker never appeared")

	// Text
	res := s.Execute(
		"task-queue", "describe",
		"--legacy-mode",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)
	// For text, just making sure our client identity is present is good enough
	s.Contains(res.Stdout.String(), s.DevServer.Options.ClientOptions.Identity)

	// JSON
	res = s.Execute(
		"task-queue", "describe",
		"-o", "json",
		"--legacy-mode",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue,
	)
	s.NoError(res.Err)
	var jsonOut struct {
		Pollers    []map[string]any `json:"pollers"`
		TaskQueues []map[string]any `json:"taskQueues"`
	}
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Equal(1, len(jsonOut.TaskQueues))
	// Check identity in the output
	s.Equal(s.DevServer.Options.ClientOptions.Identity, jsonOut.Pollers[0]["identity"])

	// Multiple partitions
	res = s.Execute(
		"task-queue", "describe",
		"--legacy-mode",
		"-o", "json",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue+"/nested",
		"--partitions-legacy", "10",
	)
	s.NoError(res.Err)
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Len(jsonOut.TaskQueues, 10)
	for partition, taskQueue := range jsonOut.TaskQueues {
		s.Equal(float64(partition), taskQueue["partition"])
	}

	res = s.Execute(
		"task-queue", "describe",
		"--legacy-mode",
		"--address", s.Address(),
		"--task-queue", "/_sys/queue/1",
	)
	s.ErrorContains(res.Err, "failed to parse task queue name: task queue family name cannot have prefix /_sys/ /_sys/queue/1")
}

func (s *SharedServerSuite) TestTaskQueue_Describe_VersioningInfo_Legacy() {
	deploymentName := uuid.NewString()
	buildId := uuid.NewString()
	version := worker.WorkerDeploymentVersion{
		DeploymentName: deploymentName,
		BuildID:        buildId,
	}
	taskQueue := uuid.NewString()

	// Start a versioned worker polling on task queue
	w := s.DevServer.StartDevWorker(s.Suite.T(), DevWorkerOptions{
		TaskQueue: taskQueue,
		Worker: worker.Options{
			DeploymentOptions: worker.DeploymentOptions{
				UseVersioning:             true,
				Version:                   version,
				DefaultVersioningBehavior: workflow.VersioningBehaviorPinned,
			},
		},
	})
	defer w.Stop()

	// Wait for deployment to appear in list
	s.EventuallyWithT(func(t *assert.CollectT) {
		res := s.Execute(
			"worker", "deployment", "list",
			"--address", s.Address(),
		)
		assert.NoError(t, res.Err)
		assert.Contains(t, res.Stdout.String(), deploymentName)
	}, 30*time.Second, 100*time.Millisecond)

	// Wait for version to be describable
	s.EventuallyWithT(func(t *assert.CollectT) {
		res := s.Execute(
			"worker", "deployment", "describe-version",
			"--address", s.Address(),
			"--deployment-name", version.DeploymentName, "--build-id", version.BuildID,
		)
		assert.NoError(t, res.Err)
	}, 30*time.Second, 100*time.Millisecond)

	// Set this version as current
	res := s.Execute(
		"worker", "deployment", "set-current-version",
		"--address", s.Address(),
		"--deployment-name", version.DeploymentName, "--build-id", version.BuildID,
		"--yes",
	)
	s.NoError(res.Err)

	// Text: describe task queue until the versioning info shows the expected current version
	s.EventuallyWithT(func(t *assert.CollectT) {
		res = s.Execute(
			"task-queue", "describe",
			"--legacy-mode",
			"--address", s.Address(),
			"--task-queue", taskQueue,
		)
		assert.NoError(t, res.Err)
		assert.Contains(t, res.Stdout.String(), "Versioning Info:")
		assert.Contains(t, res.Stdout.String(), deploymentName)
		assert.Contains(t, res.Stdout.String(), buildId)
	}, 30*time.Second, 100*time.Millisecond)
	// Confirm that the deployment name and build id are on the same line as their respective labels
	s.ContainsOnSameLine(res.Stdout.String(), "CurrentVersionDeploymentName", deploymentName)
	s.ContainsOnSameLine(res.Stdout.String(), "CurrentVersionBuildID", buildId)

	// JSON output verification
	res = s.Execute(
		"task-queue", "describe",
		"-o", "json",
		"--legacy-mode",
		"--address", s.Address(),
		"--task-queue", taskQueue,
	)
	s.NoError(res.Err)

	var jsonOut struct {
		Pollers        []map[string]any `json:"pollers"`
		TaskQueues     []map[string]any `json:"taskQueues"`
		VersioningInfo struct {
			CurrentDeploymentVersion struct {
				DeploymentName string `json:"deployment_name"`
				BuildId        string `json:"build_id"`
			} `json:"current_deployment_version"`
		} `json:"versioning_info"`
	}
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Equal(deploymentName, jsonOut.VersioningInfo.CurrentDeploymentVersion.DeploymentName)
	s.Equal(buildId, jsonOut.VersioningInfo.CurrentDeploymentVersion.BuildId)
}

func (s *SharedServerSuite) TestTaskQueue_ListPartition() {
	testTaskQueue := uuid.NewString()
	res := s.Execute(
		"task-queue", "list-partition",
		"--address", s.Address(),
		"--task-queue", testTaskQueue,
	)
	s.Contains(res.Stdout.String(), testTaskQueue)
	s.Contains(res.Stdout.String(), "Workflow Task Queue Partitions")
	s.Contains(res.Stdout.String(), "Activity Task Queue Partitions")
	s.NoError(res.Err)
}

func (s *SharedServerSuite) TestTaskQueue_ListPartitionInvalidNamespace() {
	testTaskQueue := uuid.NewString()
	res := s.Execute(
		"task-queue", "list-partition",
		"--address", s.Address(),
		"--task-queue", testTaskQueue,
		"--namespace", "invalid_namespace",
	)
	s.Error(res.Err)
	s.Contains(res.Err.Error(), "Namespace invalid_namespace is not found")
}

func (s *SharedServerSuite) TestTaskQueue_ListPartitionJsonOutput() {
	testTaskQueue := uuid.NewString()
	res := s.Execute(
		"task-queue", "list-partition",
		"--address", s.Address(),
		"--task-queue", testTaskQueue,
		"--output", "json",
	)
	s.NoError(res.Err)
	var listResp workflowservice.ListTaskQueuePartitionsResponse
	s.NoError(temporalcli.UnmarshalProtoJSONWithOptions(res.Stdout.Bytes(), &listResp, true))
	s.NotEmpty(listResp.ActivityTaskQueuePartitions)
	s.NotEmpty(listResp.WorkflowTaskQueuePartitions)
}
