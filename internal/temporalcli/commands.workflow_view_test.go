package temporalcli_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nexus-rpc/sdk-go/nexus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/temporalio/cli/internal/temporalcli"
	commandpb "go.temporal.io/api/command/v1"
	"go.temporal.io/api/common/v1"
	deploymentpb "go.temporal.io/api/deployment/v1"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	nexuspb "go.temporal.io/api/nexus/v1"
	"go.temporal.io/api/operatorservice/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/api/workflowservice/v1/workflowservicenexus"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/temporalnexus"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"go.temporal.io/server/common/payloads"
	"google.golang.org/grpc"
)

func (s *SharedServerSuite) TestWorkflow_Describe_ActivityFailing() {
	// Set activity to just continually error
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return nil, fmt.Errorf("intentional error")
	})

	s.Worker().OnDevWorkflow(func(ctx workflow.Context, input any) (any, error) {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 10 * time.Second,
			Priority: temporal.Priority{
				PriorityKey:    2,
				FairnessKey:    "tenant-a",
				FairnessWeight: 4.5,
			},
		})
		var res any
		err := workflow.ExecuteActivity(ctx, DevActivity, input).Get(ctx, &res)
		return res, err
	})

	// Start the workflow and wait until it has at least reached activity failure
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		"ignored",
	)
	s.NoError(err)
	s.Eventually(func() bool {
		resp, err := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
		s.NoError(err)
		return len(resp.PendingActivities) > 0 && resp.PendingActivities[0].LastFailure != nil
	}, 5*time.Second, 100*time.Millisecond)

	// Text
	res := s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", run.GetID(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "WorkflowId", run.GetID())
	s.Contains(out, "Pending Activities: 1")
	s.ContainsOnSameLine(out, "PriorityKey", "2")
	s.ContainsOnSameLine(out, "FairnessKey", "tenant-a")
	s.ContainsOnSameLine(out, "FairnessWeight", "4.5")
	s.ContainsOnSameLine(out, "LastFailure", "intentional error")
	s.Contains(out, "Pending Child Workflows: 0")

	// JSON
	res = s.Execute(
		"workflow", "describe",
		"-o", "json",
		"--address", s.Address(),
		"-w", run.GetID(),
	)
	s.NoError(res.Err)
	var jsonOut workflowservice.DescribeWorkflowExecutionResponse
	s.NoError(temporalcli.UnmarshalProtoJSONWithOptions(res.Stdout.Bytes(), &jsonOut, true))
	s.Equal("intentional error", jsonOut.PendingActivities[0].LastFailure.Message)
}

func (s *SharedServerSuite) TestWorkflow_Describe_Completed() {
	// Start the workflow and wait until it has at least reached activity failure
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		map[string]string{"foo": "bar"},
	)
	s.NoError(err)
	s.NoError(run.Get(s.Context, nil))

	// Text
	res := s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", run.GetID(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "Status", "COMPLETED")
	s.ContainsOnSameLine(out, "Result", `{"foo":"bar"}`)

	// JSON
	res = s.Execute(
		"workflow", "describe",
		"-o", "json",
		"--address", s.Address(),
		"-w", run.GetID(),
	)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.NotNil(jsonOut["closeEvent"])
	s.Equal(map[string]any{"foo": "bar"}, jsonOut["result"])
}

func (s *SharedServerSuite) TestWorkflow_Describe_Versioned() {
	buildIdTaskQueue := uuid.NewString()

	buildId := "id1"
	res := s.Execute(
		"task-queue", "versioning", "insert-assignment-rule",
		"--build-id", buildId,
		"-y",
		"--address", s.Address(),
		"--task-queue", buildIdTaskQueue,
		"--output", "json",
	)
	s.NoError(res.Err)

	var run client.WorkflowRun
	var err error
	s.Eventually(
		func() bool {
			run, err = s.Client.ExecuteWorkflow(
				s.Context,
				client.StartWorkflowOptions{TaskQueue: buildIdTaskQueue},
				DevWorkflow,
				map[string]string{"foo": "bar"},
			)
			s.NoError(err)

			// Text
			res = s.Execute(
				"workflow", "describe",
				"--address", s.Address(),
				"-w", run.GetID(),
			)
			s.NoError(res.Err)
			out := res.Stdout.String()
			return AssertContainsOnSameLine(out, "AssignedBuildId", buildId) == nil
		}, 10*time.Second, 100*time.Millisecond)

	// JSON
	res = s.Execute(
		"workflow", "describe",
		"-o", "json",
		"--address", s.Address(),
		"-w", run.GetID(),
	)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	execInfo, ok := jsonOut["workflowExecutionInfo"].(map[string]any)
	s.True(ok)
	s.Equal(buildId, execInfo["assignedBuildId"])
}

func (s *SharedServerSuite) TestWorkflow_Describe_NotDecodable() {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, input any) (any, error) {
		return temporalcli.RawValue{
			Payload: &common.Payload{
				Metadata: map[string][]byte{"encoding": []byte("some-encoding")},
				Data:     []byte("some-data"),
			},
		}, nil
	})
	// Start the workflow and wait until it has at least reached activity failure
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		nil, // input is irrelevant
	)
	s.NoError(err)
	s.NoError(run.Get(s.Context, nil))

	// Text
	res := s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", run.GetID(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "Status", "COMPLETED")
	s.ContainsOnSameLine(out, "ResultEncoding", "some-encoding")

	// TODO: Enable once updated to api-go >= 1.33
	// JSON
	//res = s.Execute(
	//	"workflow", "describe",
	//	"-o", "json",
	//	"--address", s.Address(),
	//	"-w", run.GetID(),
	//)
	//s.NoError(res.Err)
	//var jsonOut map[string]any
	//s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	//s.NotNil(jsonOut["closeEvent"])
	//s.Equal("some-encoding", jsonOut["resultEncoding"])
}

func (s *SharedServerSuite) TestWorkflow_Describe_ResetPoints() {
	// Start the workflow and wait until it has at least reached activity failure
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		map[string]string{"foo": "bar"},
	)
	s.NoError(err)
	s.NoError(run.Get(s.Context, nil))

	// Text
	res := s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", run.GetID(),
		"--reset-points",
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.NotContains(out, "Status")
	s.NotContains(out, "Result")
	s.Contains(out, "Auto Reset Points")

	// JSON
	res = s.Execute(
		"workflow", "describe",
		"-o", "json",
		"--address", s.Address(),
		"-w", run.GetID(),
		"--reset-points",
	)
	s.NoError(res.Err)
	var jsonOut []map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.NotNil(jsonOut[0])
	s.NotNil(jsonOut[0]["EventId"])
}

func (s *SharedServerSuite) TestWorkflow_Show_Follow() {
	s.testWorkflowShowFollow(true)
	s.testWorkflowShowFollow(false)
}

func (s *SharedServerSuite) testWorkflowShowFollow(detailed bool) {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		sigs := 0
		for {
			workflow.GetSignalChannel(ctx, "my-signal").Receive(ctx, nil)
			sigs += 1
			if sigs == 2 {
				break
			}
		}
		return "hi!", nil
	})

	// Start the workflow
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		"ignored",
	)
	s.NoError(err)

	outputCh := make(chan *CommandResult)
	// Follow the workflow
	go func() {
		args := []string{"workflow", "show",
			"--address", s.Address(),
			"-w", run.GetID(),
			"--follow"}
		if detailed {
			args = append(args, "--detailed")
		}
		res := s.Execute(args...)
		outputCh <- res
		close(outputCh)
	}()

	// Send signals to complete
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))

	// Ensure following completes
	res := <-outputCh
	s.NoError(res.Err)
	output := res.Stdout.String()
	// Confirm result present
	s.ContainsOnSameLine(output, "Result", `"hi!"`)
	s.NoError(run.Get(s.Context, nil))

	// Detailed uses sections, non-detailed uses table
	if detailed {
		s.Contains(output, "input[0]: ignored")
		s.Contains(output, "signalName: my-signal")
	} else {
		s.Contains(output, "WorkflowExecutionSignaled")
	}
}

func (s *SharedServerSuite) TestWorkflow_Show_NoFollow() {
	s.testWorkflowShowNoFollow(true)
	s.testWorkflowShowNoFollow(false)
}
func (s *SharedServerSuite) testWorkflowShowNoFollow(detailed bool) {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		sigs := 0
		for {
			workflow.GetSignalChannel(ctx, "my-signal").Receive(ctx, nil)
			sigs += 1
			if sigs == 2 {
				break
			}
		}
		return "hi!", nil
	})

	// Start the workflow
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		"ignored",
	)
	s.NoError(err)

	args := []string{"workflow", "show",
		"--address", s.Address(),
		"-w", run.GetID()}
	if detailed {
		args = append(args, "--detailed")
	}
	res := s.Execute(args...)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.NotContains(out, "my-signal")
	s.NotContains(out, "Results:")

	// Send signals to complete
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))
	s.NoError(run.Get(s.Context, nil))

	res = s.Execute(args...)
	s.NoError(res.Err)
	out = res.Stdout.String()
	if detailed {
		s.Contains(out, "my-signal")
	}
	s.ContainsOnSameLine(out, "Result", `"hi!"`)
}

func (s *SharedServerSuite) TestWorkflow_Show_JSON() {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		sigs := 0
		for {
			workflow.GetSignalChannel(ctx, "my-signal").Receive(ctx, nil)
			sigs += 1
			if sigs == 2 {
				break
			}
		}
		return "hi!", nil
	})

	// Start the workflow
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		"workflow-param",
	)
	s.NoError(err)

	res := s.Execute(
		"workflow", "show",
		"--address", s.Address(),
		"-w", run.GetID(),
		"-o", "json",
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.Contains(out, `"events": [`)
	s.Contains(out, `"eventType": "EVENT_TYPE_WORKFLOW_EXECUTION_STARTED"`)
	// Make sure payloads are still encoded non-shorthand
	s.Contains(out, base64.StdEncoding.EncodeToString([]byte(`"workflow-param"`)))

	// Send signals to complete
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))
	s.NoError(run.Get(s.Context, nil))

	res = s.Execute(
		"workflow", "show",
		"--address", s.Address(),
		"-w", run.GetID(),
		"-o", "json",
	)
	s.NoError(res.Err)
	out = res.Stdout.String()
	s.Contains(out, `"events": [`)
	s.Contains(out, `"signalName": "my-signal"`)
	s.NotContains(out, "Results:")
}

func (s *SharedServerSuite) TestWorkflow_Show_Reverse() {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		workflow.GetSignalChannel(ctx, "my-signal").Receive(ctx, nil)
		return "hi!", nil
	})

	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		"ignored",
	)
	s.NoError(err)
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))
	s.NoError(run.Get(s.Context, nil))

	res := s.Execute(
		"workflow", "show",
		"--address", s.Address(),
		"-w", run.GetID(),
		"--reverse",
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	completedIdx := strings.Index(out, "WorkflowExecutionCompleted")
	startedIdx := strings.Index(out, "WorkflowExecutionStarted")
	s.Greater(completedIdx, -1, "output should include the completed event")
	s.Greater(startedIdx, -1, "output should include the started event")
	s.Less(completedIdx, startedIdx, "completed event should appear before started event in reverse order")
}

func (s *SharedServerSuite) TestWorkflow_Show_Reverse_JSON() {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		workflow.GetSignalChannel(ctx, "my-signal").Receive(ctx, nil)
		return "hi!", nil
	})

	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		"workflow-param",
	)
	s.NoError(err)
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))
	s.NoError(run.Get(s.Context, nil))

	res := s.Execute(
		"workflow", "show",
		"--address", s.Address(),
		"-w", run.GetID(),
		"--reverse",
		"-o", "json",
	)
	s.NoError(res.Err)
	out := res.Stdout.String()

	var parsed struct {
		Events []struct {
			EventId string `json:"eventId"`
		} `json:"events"`
	}
	s.NoError(json.Unmarshal([]byte(out), &parsed))
	s.GreaterOrEqual(len(parsed.Events), 2)
	prev := int64(-1)
	for i, e := range parsed.Events {
		id, err := strconv.ParseInt(e.EventId, 10, 64)
		s.NoError(err)
		if i > 0 {
			s.Less(id, prev, "event %d (id=%d) should have smaller eventId than previous (%d) in reverse order", i, id, prev)
		}
		prev = id
	}
}

func (s *SharedServerSuite) TestWorkflow_Show_Reverse_RejectsFollow() {
	res := s.Execute(
		"workflow", "show",
		"--address", s.Address(),
		"-w", "does-not-matter",
		"--reverse",
		"--follow",
	)
	s.Error(res.Err)
	s.ErrorContains(res.Err, "--reverse cannot be combined with --follow")
}

func (s *SharedServerSuite) TestWorkflow_List() {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		return a, nil
	})

	// Start the workflow
	for i := 0; i < 3; i++ {
		run, err := s.Client.ExecuteWorkflow(
			s.Context,
			client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
			DevWorkflow,
			strconv.Itoa(i),
		)
		s.NoError(err)
		s.NoError(run.Get(s.Context, nil))
	}

	res := s.Execute(
		"workflow", "list",
		"--address", s.Address(),
		"--query", fmt.Sprintf(`TaskQueue="%s"`, s.Worker().Options.TaskQueue),
		"--page-size", "1",
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "Completed", "DevWorkflow")
	s.Equal(3, strings.Count(out, "DevWorkflow"))

	// JSON
	res = s.Execute(
		"workflow", "list",
		"--address", s.Address(),
		"--query", fmt.Sprintf(`TaskQueue="%s"`, s.Worker().Options.TaskQueue),
		"-o", "json",
	)
	s.NoError(res.Err)
	// Output is currently a series of JSON objects
	out = res.Stdout.String()
	s.ContainsOnSameLine(out, "name", "DevWorkflow")
	s.ContainsOnSameLine(out, "status", "WORKFLOW_EXECUTION_STATUS_COMPLETED")
}

func (s *SharedServerSuite) TestWorkflow_Count() {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, shouldComplete any) (any, error) {
		// Only complete if shouldComplete is a true bool
		shouldCompleteBool, _ := shouldComplete.(bool)
		return nil, workflow.Await(ctx, func() bool { return shouldCompleteBool })
	})

	// Create 3 that complete and 2 that don't
	for i := 0; i < 5; i++ {
		_, err := s.Client.ExecuteWorkflow(
			s.Context,
			client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
			DevWorkflow,
			i < 3,
		)
		s.NoError(err)
	}

	// List and confirm they are all there in expected statuses
	s.Eventually(
		func() bool {
			resp, err := s.Client.ListWorkflow(s.Context, &workflowservice.ListWorkflowExecutionsRequest{
				Query: "TaskQueue = '" + s.Worker().Options.TaskQueue + "'",
			})
			s.NoError(err)
			var completed, running int
			for _, exec := range resp.Executions {
				if exec.Status == enums.WORKFLOW_EXECUTION_STATUS_COMPLETED {
					completed++
				} else if exec.Status == enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
					running++
				}
			}
			return completed == 3 && running == 2
		},
		10*time.Second,
		100*time.Millisecond,
	)

	// Simple count w/out grouping
	res := s.Execute(
		"workflow", "count",
		"--address", s.Address(),
		"--query", "TaskQueue = '"+s.Worker().Options.TaskQueue+"'",
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.Equal("Total: 5", strings.TrimSpace(out))

	// Grouped
	res = s.Execute(
		"workflow", "count",
		"--address", s.Address(),
		"--query", "TaskQueue = '"+s.Worker().Options.TaskQueue+"' GROUP BY ExecutionStatus",
	)
	s.NoError(res.Err)
	out = res.Stdout.String()
	s.Contains(out, "Total: 5")
	s.Contains(out, "Group total: 2, values: Running")
	s.Contains(out, "Group total: 3, values: Completed")

	// Simple count w/out grouping JSON
	res = s.Execute(
		"workflow", "count",
		"--address", s.Address(),
		"--query", "TaskQueue = '"+s.Worker().Options.TaskQueue+"'",
		"-o", "json",
	)
	s.NoError(res.Err)
	out = res.Stdout.String()
	// Proto JSON makes this count a string
	s.Contains(out, `"count": "5"`)

	// Grouped JSON
	res = s.Execute(
		"workflow", "count",
		"--address", s.Address(),
		"--query", "TaskQueue = '"+s.Worker().Options.TaskQueue+"' GROUP BY ExecutionStatus",
		"-o", "jsonl",
	)
	s.NoError(res.Err)
	out = res.Stdout.String()
	s.Contains(out, `"count":"5"`)
	s.Contains(out, `{"groupValues":["Running"],"count":"2"}`)
	s.Contains(out, `{"groupValues":["Completed"],"count":"3"}`)
}

func (s *SharedServerSuite) TestWorkflow_Describe_Deployment() {
	buildId := uuid.NewString()
	deploymentName := uuid.NewString()
	// Workflow that waits to be canceled.
	waitingWorkflow := func(ctx workflow.Context) error {
		ctx.Done().Receive(ctx, nil)
		return ctx.Err()
	}
	version := worker.WorkerDeploymentVersion{
		DeploymentName: deploymentName,
		BuildID:        buildId,
	}
	w := s.DevServer.StartDevWorker(s.Suite.T(), DevWorkerOptions{
		Worker: worker.Options{
			DeploymentOptions: worker.DeploymentOptions{
				UseVersioning:             true,
				Version:                   version,
				DefaultVersioningBehavior: workflow.VersioningBehaviorPinned,
			},
		},
		Workflows: []any{waitingWorkflow},
	})
	defer w.Stop()

	s.EventuallyWithT(func(t *assert.CollectT) {
		res := s.Execute(
			"worker", "deployment", "list",
			"--address", s.Address(),
		)
		assert.NoError(t, res.Err)
		assert.Contains(t, res.Stdout.String(), deploymentName)
	}, 30*time.Second, 100*time.Millisecond)

	s.EventuallyWithT(func(t *assert.CollectT) {
		res := s.Execute(
			"worker", "deployment", "describe-version",
			"--address", s.Address(),
			"--deployment-name", version.DeploymentName,
			"--build-id", version.BuildID,
		)
		assert.NoError(t, res.Err)
	}, 30*time.Second, 100*time.Millisecond)

	res := s.Execute(
		"worker", "deployment", "set-current-version",
		"--address", s.Address(),
		"--deployment-name", version.DeploymentName,
		"--build-id", version.BuildID,
		"--yes",
	)
	s.NoError(res.Err)

	// Start the workflow and wait until the operation is started.
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: w.Options.TaskQueue},
		waitingWorkflow,
	)
	s.NoError(err)

	s.EventuallyWithT(func(t *assert.CollectT) {
		res = s.Execute(
			"workflow", "describe",
			"--address", s.Address(),
			"-w", run.GetID(),
		)
		assert.NoError(t, res.Err)
		assert.Contains(t, res.Stdout.String(), version.DeploymentName)
		assert.Contains(t, res.Stdout.String(), version.BuildID)
		assert.Contains(t, res.Stdout.String(), "Pinned")
	}, 30*time.Second, 100*time.Millisecond)

	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "Behavior", "Pinned")
	s.ContainsOnSameLine(out, "DeploymentName", version.DeploymentName)
	s.ContainsOnSameLine(out, "BuildId", version.BuildID)

	// json
	res = s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", run.GetID(),
		"--output", "json",
	)
	s.NoError(res.Err)

	var jsonResp workflowservice.DescribeWorkflowExecutionResponse
	s.NoError(temporalcli.UnmarshalProtoJSONWithOptions(res.Stdout.Bytes(), &jsonResp, true))
	versioningInfo := jsonResp.WorkflowExecutionInfo.VersioningInfo
	s.Equal("Pinned", versioningInfo.Behavior.String())
	s.Equal(version.BuildID, versioningInfo.DeploymentVersion.BuildId)
	s.Equal(version.DeploymentName, versioningInfo.DeploymentVersion.DeploymentName)
	s.Nil(versioningInfo.VersioningOverride)
}

func (s *SharedServerSuite) TestWorkflow_Describe_OneTimeOverride() {
	workflowID := "workflow-" + uuid.NewString()
	runID := "run-" + uuid.NewString()
	taskQueue := "task-queue-" + uuid.NewString()
	baseDeploymentName := "base-deployment-" + uuid.NewString()
	baseBuildID := "base-build-" + uuid.NewString()
	targetDeploymentName := "target-deployment-" + uuid.NewString()
	targetBuildID := "target-build-" + uuid.NewString()

	var lastRequestLock sync.Mutex
	var describeRequest *workflowservice.DescribeWorkflowExecutionRequest
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			if r, ok := req.(*workflowservice.DescribeWorkflowExecutionRequest); ok {
				lastRequestLock.Lock()
				describeRequest = r
				lastRequestLock.Unlock()

				resp := reply.(*workflowservice.DescribeWorkflowExecutionResponse)
				resp.WorkflowExecutionInfo = &workflowpb.WorkflowExecutionInfo{
					Execution: &common.WorkflowExecution{
						WorkflowId: workflowID,
						RunId:      runID,
					},
					Type:      &common.WorkflowType{Name: "DevWorkflow"},
					Status:    enums.WORKFLOW_EXECUTION_STATUS_RUNNING,
					TaskQueue: taskQueue,
					VersioningInfo: &workflowpb.WorkflowExecutionVersioningInfo{
						Behavior: enums.VERSIONING_BEHAVIOR_AUTO_UPGRADE,
						DeploymentVersion: &deploymentpb.WorkerDeploymentVersion{
							DeploymentName: baseDeploymentName,
							BuildId:        baseBuildID,
						},
						VersioningOverride: &workflowpb.VersioningOverride{
							Override: &workflowpb.VersioningOverride_OneTime{
								OneTime: &workflowpb.VersioningOverride_OneTimeOverride{
									TargetDeploymentVersion: &deploymentpb.WorkerDeploymentVersion{
										DeploymentName: targetDeploymentName,
										BuildId:        targetBuildID,
									},
								},
							},
						},
					},
				}
				return nil
			}
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	res := s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", workflowID,
		"-r", runID,
	)
	require.NoError(s.T(), res.Err)

	lastRequestLock.Lock()
	req := describeRequest
	lastRequestLock.Unlock()

	require.NotNil(s.T(), req)
	s.Equal(workflowID, req.GetExecution().GetWorkflowId())
	s.Equal(runID, req.GetExecution().GetRunId())

	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "Behavior", "AutoUpgrade")
	s.ContainsOnSameLine(out, "DeploymentName", baseDeploymentName)
	s.ContainsOnSameLine(out, "BuildId", baseBuildID)
	s.ContainsOnSameLine(out, "OverrideBehavior", "OneTime")
	s.ContainsOnSameLine(out, "OverrideTargetVersionDeploymentName", targetDeploymentName)
	s.ContainsOnSameLine(out, "OverrideTargetVersionBuildId", targetBuildID)

	res = s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", workflowID,
		"-r", runID,
		"--output", "json",
	)
	require.NoError(s.T(), res.Err)

	var jsonResp workflowservice.DescribeWorkflowExecutionResponse
	require.NoError(s.T(), temporalcli.UnmarshalProtoJSONWithOptions(res.Stdout.Bytes(), &jsonResp, true))
	versioningInfo := jsonResp.GetWorkflowExecutionInfo().GetVersioningInfo()
	require.NotNil(s.T(), versioningInfo)
	s.Equal(enums.VERSIONING_BEHAVIOR_AUTO_UPGRADE, versioningInfo.GetBehavior())
	s.Equal(baseDeploymentName, versioningInfo.GetDeploymentVersion().GetDeploymentName())
	s.Equal(baseBuildID, versioningInfo.GetDeploymentVersion().GetBuildId())
	oneTime := versioningInfo.GetVersioningOverride().GetOneTime()
	require.NotNil(s.T(), oneTime)
	s.Equal(targetDeploymentName, oneTime.GetTargetDeploymentVersion().GetDeploymentName())
	s.Equal(targetBuildID, oneTime.GetTargetDeploymentVersion().GetBuildId())
}

func (s *SharedServerSuite) TestWorkflow_Describe_NexusOperationAndCallback() {
	handlerWorkflowID := uuid.NewString()
	endpointName := validEndpointName(s.T())

	// Workflow that waits to be canceled.
	handlerWorkflow := func(ctx workflow.Context, input nexus.NoValue) (nexus.NoValue, error) {
		ctx.Done().Receive(ctx, nil)
		return nil, ctx.Err()
	}

	// Expose the workflow above as an operation.
	op := temporalnexus.NewWorkflowRunOperation("test-op", handlerWorkflow, func(ctx context.Context, _ nexus.NoValue, opts nexus.StartOperationOptions) (client.StartWorkflowOptions, error) {
		return client.StartWorkflowOptions{ID: handlerWorkflowID}, nil
	})
	service := nexus.NewService("test-service")
	s.NoError(service.Register(op))

	// Call the operation from this workflow.
	callerWorkflow := func(ctx workflow.Context) error {
		client := workflow.NewNexusClient(endpointName, service.Name)
		opCtx, cancel := workflow.WithCancel(ctx)
		fut := client.ExecuteOperation(opCtx, op, nil, workflow.NexusOperationOptions{})
		var exec workflow.NexusOperationExecution
		if err := fut.GetNexusOperationExecution().Get(ctx, &exec); err != nil {
			return err
		}
		// Cancel the operation on this signal.
		ch := workflow.GetSignalChannel(ctx, "cancel-op")
		ch.Receive(ctx, nil)
		cancel()
		// Wait for the operation to be canceled.
		return fut.Get(ctx, nil)
	}

	w := s.DevServer.StartDevWorker(s.Suite.T(), DevWorkerOptions{
		Workflows:     []any{handlerWorkflow, callerWorkflow},
		NexusServices: []*nexus.Service{service},
	})
	defer w.Stop()

	// Create an endpoint for this test.
	_, err := s.Client.OperatorService().CreateNexusEndpoint(s.Context, &operatorservice.CreateNexusEndpointRequest{
		Spec: &nexuspb.EndpointSpec{
			Name: endpointName,
			Target: &nexuspb.EndpointTarget{
				Variant: &nexuspb.EndpointTarget_Worker_{
					Worker: &nexuspb.EndpointTarget_Worker{
						Namespace: s.Namespace(),
						TaskQueue: w.Options.TaskQueue,
					},
				},
			},
		},
	})
	s.NoError(err)

	// Start the workflow and wait until the operation is started.
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: w.Options.TaskQueue},
		callerWorkflow,
	)
	s.NoError(err)

	// Wait for the operation to be started.
	s.Eventually(func() bool {
		resp, err := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
		s.NoError(err)
		return len(resp.PendingNexusOperations) > 0 && resp.PendingNexusOperations[0].State == enums.PENDING_NEXUS_OPERATION_STATE_STARTED
	}, 30*time.Second, 100*time.Millisecond)

	// Operations - Text
	res := s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", run.GetID(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "WorkflowId", run.GetID())
	s.Contains(out, "Pending Nexus Operations: 1")
	s.ContainsOnSameLine(out, "Endpoint", endpointName)
	s.ContainsOnSameLine(out, "Service", "test-service")
	s.ContainsOnSameLine(out, "Operation", "test-op")

	// Operations - JSON
	res = s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", run.GetID(),
		"--output", "json",
	)
	s.NoError(res.Err)
	var callerDesc workflowservice.DescribeWorkflowExecutionResponse
	s.NoError(temporalcli.UnmarshalProtoJSONWithOptions(res.Stdout.Bytes(), &callerDesc, true))
	s.Equal(endpointName, callerDesc.PendingNexusOperations[0].Endpoint)
	s.Equal("test-service", callerDesc.PendingNexusOperations[0].Service)
	s.Equal("test-op", callerDesc.PendingNexusOperations[0].Operation)

	// Cancel the operation and check the callback on the handler workflow.
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), run.GetRunID(), "cancel-op", nil))
	s.ErrorAs(run.Get(s.Context, nil), new(*temporal.CanceledError))

	// Callbacks - Text
	res = s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", handlerWorkflowID,
	)
	s.NoError(res.Err)
	out = res.Stdout.String()
	s.ContainsOnSameLine(out, "WorkflowId", handlerWorkflowID)
	s.Contains(out, "Callbacks: 1")
	s.ContainsOnSameLine(out, "URL", "temporal://system")
	s.ContainsOnSameLine(out, "Trigger", "WorkflowClosed")
	s.ContainsOnSameLine(out, "State", "Succeeded")

	// Callbacks - JSON
	res = s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", handlerWorkflowID,
		"--output", "json",
	)
	s.NoError(res.Err)
	var handlerDesc workflowservice.DescribeWorkflowExecutionResponse
	s.NoError(temporalcli.UnmarshalProtoJSONWithOptions(res.Stdout.Bytes(), &handlerDesc, true))
	s.Equal(enums.CALLBACK_STATE_SUCCEEDED, handlerDesc.Callbacks[0].State)
}

func (s *SharedServerSuite) TestWorkflow_Describe_NexusOperationBlocked() {
	endpointName := validEndpointName(s.T())

	// Call an operation that has no handler registered.
	callerWorkflow := func(ctx workflow.Context) error {
		client := workflow.NewNexusClient(endpointName, "test-service")
		fut := client.ExecuteOperation(ctx, "test-op", nil, workflow.NexusOperationOptions{})
		// No handler is registered, the operation will fail and trigger the circuit breaker.
		return fut.GetNexusOperationExecution().Get(ctx, nil)
	}

	w := s.DevServer.StartDevWorker(s.Suite.T(), DevWorkerOptions{
		Workflows: []any{callerWorkflow},
	})
	defer w.Stop()

	// Create an endpoint for this test pointing to a worker target.
	// The worker has no handler for "test-service"/"test-op", so requests will fail
	// and eventually trigger the circuit breaker.
	_, err := s.Client.OperatorService().CreateNexusEndpoint(
		s.Context,
		&operatorservice.CreateNexusEndpointRequest{
			Spec: &nexuspb.EndpointSpec{
				Name: endpointName,
				Target: &nexuspb.EndpointTarget{
					Variant: &nexuspb.EndpointTarget_Worker_{
						Worker: &nexuspb.EndpointTarget_Worker{
							Namespace: s.Namespace(),
							TaskQueue: w.Options.TaskQueue,
						},
					},
				},
			},
		},
	)
	s.NoError(err)

	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: w.Options.TaskQueue},
		callerWorkflow,
	)
	s.NoError(err)

	// Start another workflow so it will trigger the circuit breaker faster.
	dummyRun, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: w.Options.TaskQueue},
		callerWorkflow,
	)
	s.NoError(err)

	// Wait for the operation to be blocked
	s.Eventually(func() bool {
		resp, err := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
		s.NoError(err)
		return len(resp.PendingNexusOperations) > 0 &&
			resp.PendingNexusOperations[0].State == enums.PENDING_NEXUS_OPERATION_STATE_BLOCKED
	}, 60*time.Second, 100*time.Millisecond)

	// Operations - Text
	res := s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", run.GetID(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "WorkflowId", run.GetID())
	s.Contains(out, "Pending Nexus Operations: 1")
	s.ContainsOnSameLine(out, "Endpoint", endpointName)
	s.ContainsOnSameLine(out, "Service", "test-service")
	s.ContainsOnSameLine(out, "Operation", "test-op")
	s.ContainsOnSameLine(out, "BlockedReason", "The circuit breaker is open.")

	res = s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", run.GetID(),
		"--output", "json",
	)
	s.NoError(res.Err)
	var callerDesc workflowservice.DescribeWorkflowExecutionResponse
	s.NoError(temporalcli.UnmarshalProtoJSONWithOptions(res.Stdout.Bytes(), &callerDesc, true))
	s.Equal(endpointName, callerDesc.PendingNexusOperations[0].Endpoint)
	s.Equal("test-service", callerDesc.PendingNexusOperations[0].Service)
	s.Equal("test-op", callerDesc.PendingNexusOperations[0].Operation)
	s.Equal(enums.PENDING_NEXUS_OPERATION_STATE_BLOCKED, callerDesc.PendingNexusOperations[0].State)
	s.Equal("The circuit breaker is open.", callerDesc.PendingNexusOperations[0].BlockedReason)

	s.NoError(s.Client.TerminateWorkflow(s.Context, run.GetID(), run.GetRunID(), ""))
	s.NoError(s.Client.TerminateWorkflow(s.Context, dummyRun.GetID(), dummyRun.GetRunID(), ""))
}

func (s *SharedServerSuite) Test_WorkflowResult() {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		sigs := 0
		for {
			var val string
			workflow.GetSignalChannel(ctx, "my-signal").Receive(ctx, &val)
			if val == "fail" {
				return nil, fmt.Errorf("failed on purpose")
			}
			sigs += 1
			if sigs == 2 {
				break
			}
		}
		return "hi!", nil
	})

	// Start the workflow
	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		"ignored",
	)
	s.NoError(err)
	// Send signals to complete
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", nil))

	args := []string{"workflow", "result",
		"--address", s.Address(),
		"-w", run.GetID()}
	res := s.Execute(args...)
	s.NoError(res.Err)
	output := res.Stdout.String()
	// Confirm result present
	s.ContainsOnSameLine(output, "Status", "COMPLETED")
	s.ContainsOnSameLine(output, "Result", `"hi!"`)

	s.NoError(run.Get(s.Context, nil))

	// JSON
	args = []string{"workflow", "result",
		"--address", s.Address(),
		"-w", run.GetID(),
		"-o", "json"}
	res = s.Execute(args...)
	s.NoError(res.Err)
	output = res.Stdout.String()
	// Confirm result present
	s.Contains(output, `"status": "COMPLETED"`)
	s.Contains(output, `"result": "hi!"`)
	s.Contains(output, "workflowExecutionCompletedEventAttributes")

	// Failed version
	run, err = s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		"ignored",
	)
	s.NoError(err)
	s.NoError(s.Client.SignalWorkflow(s.Context, run.GetID(), "", "my-signal", "fail"))

	args = []string{"workflow", "result",
		"--address", s.Address(),
		"-w", run.GetID()}
	res = s.Execute(args...)
	s.Error(res.Err)
	output = res.Stdout.String()
	// Confirm result present
	s.ContainsOnSameLine(output, "Status", "FAILED")
	s.ContainsOnSameLine(output, "Message", "failed on purpose")

	s.Error(run.Get(s.Context, nil))

	// JSON
	args = []string{"workflow", "result",
		"--address", s.Address(),
		"-w", run.GetID(),
		"-o", "json"}
	res = s.Execute(args...)
	s.Error(res.Err)
	output = res.Stdout.String()
	// Confirm result present
	s.Contains(output, `"status": "FAILED"`)
	s.Contains(output, `"message": "failed on purpose"`)
	s.Contains(output, "workflowExecutionFailedEventAttributes")
}

func (s *SharedServerSuite) TestWorkflow_Describe_WorkflowMetadata() {
	workflowId := uuid.NewString()

	s.Worker().OnDevWorkflow(func(ctx workflow.Context, input any) (any, error) {
		return map[string]string{"foo": "bar"}, nil
	})

	res := s.Execute(
		"workflow", "start",
		"--address", s.Address(),
		"--task-queue", s.Worker().Options.TaskQueue,
		"--type", "DevWorkflow",
		"--workflow-id", workflowId,
		"--static-summary", "summie",
		"--static-details", "deets",
	)
	s.NoError(res.Err)

	// Text
	res = s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", workflowId,
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "StaticSummary", "summie")
	s.ContainsOnSameLine(out, "StaticDetails", "deets")

	// JSON
	res = s.Execute(
		"workflow", "describe",
		"-o", "json",
		"--address", s.Address(),
		"-w", workflowId,
	)
	s.NoError(res.Err)
	var jsonOut workflowservice.DescribeWorkflowExecutionResponse
	s.NoError(temporalcli.UnmarshalProtoJSONWithOptions(res.Stdout.Bytes(), &jsonOut, true))
	s.NotNil(jsonOut.ExecutionConfig.UserMetadata.Summary)
	s.NotNil(jsonOut.ExecutionConfig.UserMetadata.Details)
}

func (s *SharedServerSuite) TestWorkflow_Describe_RootWorkflow() {
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, input any) (any, error) {
		if input.(string) == "child" {
			return "done", nil
		}
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 10 * time.Second,
		})
		childHandle := workflow.ExecuteChildWorkflow(ctx, DevWorkflow, "child")
		var childWE workflow.Execution
		err := childHandle.GetChildWorkflowExecution().Get(ctx, &childWE)
		if err != nil {
			return nil, err
		}
		err = childHandle.Get(ctx, nil)
		if err != nil {
			return nil, err
		}
		return childWE.ID, err
	})

	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: s.Worker().Options.TaskQueue},
		DevWorkflow,
		"ignored",
	)
	s.NoError(err)
	var wfRes string
	err = run.Get(s.Context, &wfRes)
	s.NoError(err)

	// Text
	res := s.Execute(
		"workflow", "describe",
		"--address", s.Address(),
		"-w", wfRes,
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "ParentWorkflowId", run.GetID())
	s.ContainsOnSameLine(out, "ParentRunId", run.GetRunID())
	s.ContainsOnSameLine(out, "RootWorkflowId", run.GetID())
	s.ContainsOnSameLine(out, "RootRunId", run.GetRunID())

	// JSON
	res = s.Execute(
		"workflow", "describe",
		"-o", "json",
		"--address", s.Address(),
		"-w", wfRes,
	)
	s.NoError(res.Err)
	var jsonOut workflowservice.DescribeWorkflowExecutionResponse
	s.NoError(temporalcli.UnmarshalProtoJSONWithOptions(res.Stdout.Bytes(), &jsonOut, true))
	s.Equal(run.GetID(), jsonOut.WorkflowExecutionInfo.ParentExecution.GetWorkflowId())
	s.Equal(run.GetRunID(), jsonOut.WorkflowExecutionInfo.ParentExecution.GetRunId())
	s.Equal(run.GetID(), jsonOut.WorkflowExecutionInfo.RootExecution.GetWorkflowId())
	s.Equal(run.GetRunID(), jsonOut.WorkflowExecutionInfo.RootExecution.GetRunId())
}

// temporalSystemNexusEndpointName is the reserved endpoint name for Temporal system
// Nexus operations (mirrors the unexported temporalSystemNexusEndpoint constant in the
// production code; reproduced here as a literal because the constant is not exported).
const temporalSystemNexusEndpointName = "__temporal_system"

// runSystemNexusSWSWorkflow drives a SignalWithStartWorkflowExecution Nexus operation
// against the __temporal_system endpoint from a raw-polled caller workflow, waits for it
// to complete, then completes the caller. Returns the caller workflow ID. The target
// workflow is registered for cleanup via s.T().Cleanup. The SDK cannot be used here
// because it refuses endpoints with the reserved "__temporal_" prefix.
func (s *SharedServerSuite) runSystemNexusSWSWorkflow(ctx context.Context) string {
	callerTaskQueue := "cli-sys-nexus-caller-" + uuid.NewString()
	targetTaskQueue := "cli-sys-nexus-target-" + uuid.NewString()
	targetWorkflowID := "cli-sys-nexus-target-" + uuid.NewString()
	callerWorkflowID := "cli-sys-nexus-caller-" + uuid.NewString()

	startResp, err := s.Client.WorkflowService().StartWorkflowExecution(ctx, &workflowservice.StartWorkflowExecutionRequest{
		Namespace:    s.Namespace(),
		WorkflowId:   callerWorkflowID,
		WorkflowType: &common.WorkflowType{Name: "caller-workflow"},
		TaskQueue:    &taskqueuepb.TaskQueue{Name: callerTaskQueue, Kind: enums.TASK_QUEUE_KIND_NORMAL},
		RequestId:    uuid.NewString(),
	})
	s.NoError(err)

	pollResp, err := s.Client.WorkflowService().PollWorkflowTaskQueue(ctx, &workflowservice.PollWorkflowTaskQueueRequest{
		Namespace: s.Namespace(),
		TaskQueue: &taskqueuepb.TaskQueue{Name: callerTaskQueue, Kind: enums.TASK_QUEUE_KIND_NORMAL},
		Identity:  "cli-test",
	})
	s.NoError(err)
	s.Equal(callerWorkflowID, pollResp.WorkflowExecution.WorkflowId)
	s.Equal(startResp.RunId, pollResp.WorkflowExecution.RunId)

	_, err = s.Client.WorkflowService().RespondWorkflowTaskCompleted(ctx, &workflowservice.RespondWorkflowTaskCompletedRequest{
		Identity:  "cli-test",
		TaskToken: pollResp.TaskToken,
		Commands: []*commandpb.Command{
			{
				CommandType: enums.COMMAND_TYPE_SCHEDULE_NEXUS_OPERATION,
				Attributes: &commandpb.Command_ScheduleNexusOperationCommandAttributes{
					ScheduleNexusOperationCommandAttributes: &commandpb.ScheduleNexusOperationCommandAttributes{
						Endpoint:  temporalSystemNexusEndpointName,
						Service:   workflowservicenexus.TemporalAPIWorkflowserviceV1WorkflowService.ServiceName,
						Operation: workflowservicenexus.TemporalAPIWorkflowserviceV1WorkflowService.SignalWithStartWorkflowExecution.Name(),
						Input: payloads.MustEncodeSingle(&workflowservice.SignalWithStartWorkflowExecutionRequest{
							WorkflowId:   targetWorkflowID,
							SignalName:   "cli-test-signal",
							WorkflowType: &common.WorkflowType{Name: "target-workflow"},
							TaskQueue:    &taskqueuepb.TaskQueue{Name: targetTaskQueue},
						}),
					},
				},
			},
		},
	})
	s.NoError(err)
	s.T().Cleanup(func() {
		_ = s.Client.TerminateWorkflow(context.Background(), targetWorkflowID, "", "test cleanup")
	})

	pollResp, err = s.Client.WorkflowService().PollWorkflowTaskQueue(ctx, &workflowservice.PollWorkflowTaskQueueRequest{
		Namespace: s.Namespace(),
		TaskQueue: &taskqueuepb.TaskQueue{Name: callerTaskQueue, Kind: enums.TASK_QUEUE_KIND_NORMAL},
		Identity:  "cli-test",
	})
	s.NoError(err)

	var sawCompleted bool
	for _, e := range pollResp.History.Events {
		if e.GetNexusOperationCompletedEventAttributes() != nil {
			sawCompleted = true
			break
		}
		if attrs := e.GetNexusOperationFailedEventAttributes(); attrs != nil {
			s.FailNow("SignalWithStartWorkflowExecution Nexus operation failed", "failure: %v", attrs.Failure)
		}
	}
	s.True(sawCompleted, "expected a NexusOperationCompleted event in caller history before completing the caller workflow")

	_, err = s.Client.WorkflowService().RespondWorkflowTaskCompleted(ctx, &workflowservice.RespondWorkflowTaskCompletedRequest{
		Identity:  "cli-test",
		TaskToken: pollResp.TaskToken,
		Commands: []*commandpb.Command{{
			CommandType: enums.COMMAND_TYPE_COMPLETE_WORKFLOW_EXECUTION,
			Attributes: &commandpb.Command_CompleteWorkflowExecutionCommandAttributes{
				CompleteWorkflowExecutionCommandAttributes: &commandpb.CompleteWorkflowExecutionCommandAttributes{},
			},
		}},
	})
	s.NoError(err)
	return callerWorkflowID
}

// TestWorkflow_Show_SystemNexusOperationTransformsTypeNames drives a SignalWithStart
// Nexus operation against the __temporal_system endpoint from inside a workflow, then
// verifies that `workflow show` (default table mode) renders the resulting history
// events using the operation-prefixed names (e.g. SignalWithStartWorkflowExecutionScheduled)
// instead of the generic NexusOperation* names.
func (s *SharedServerSuite) TestWorkflow_Show_SystemNexusOperationTransformsTypeNames() {
	ctx, cancel := context.WithTimeout(s.Context, 60*time.Second)
	defer cancel()

	callerWorkflowID := s.runSystemNexusSWSWorkflow(ctx)

	res := s.Execute(
		"workflow", "show",
		"--address", s.Address(),
		"-w", callerWorkflowID,
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.Contains(out, "SignalWithStartWorkflowExecutionScheduled", "expected transformed Scheduled name in show output")
	s.Contains(out, "SignalWithStartWorkflowExecutionCompleted", "expected transformed Completed name in show output")
	s.NotContains(out, "NexusOperationScheduled", "raw event type name should be replaced by the unwrapped form")
	s.NotContains(out, "NexusOperationCompleted", "raw event type name should be replaced by the unwrapped form")
}

// TestWorkflow_Show_JSONOutputDoesNotUnwrapSystemNexus pins down that `workflow show -o json`
// emits the raw history.History proto for system Nexus operations — no event-type name
// rewriting and no "unwrappedInput"/"unwrappedResult" injection. JSON output must stay
// compatible with SDK replayers, which need the exact serialized history the server stored.
func (s *SharedServerSuite) TestWorkflow_Show_JSONOutputDoesNotUnwrapSystemNexus() {
	ctx, cancel := context.WithTimeout(s.Context, 60*time.Second)
	defer cancel()

	callerWorkflowID := s.runSystemNexusSWSWorkflow(ctx)

	res := s.Execute(
		"workflow", "show",
		"--address", s.Address(),
		"-w", callerWorkflowID,
		"-o", "json",
	)
	s.NoError(res.Err)
	raw := res.Stdout.String()

	// Negative assertions: none of the text-mode transformations may bleed into JSON.
	s.NotContains(raw, "SignalWithStartWorkflowExecutionScheduled",
		"JSON output must not rewrite NEXUS_OPERATION_SCHEDULED to the operation-prefixed name")
	s.NotContains(raw, "SignalWithStartWorkflowExecutionCompleted",
		"JSON output must not rewrite NEXUS_OPERATION_COMPLETED to the operation-prefixed name")
	s.NotContains(raw, "unwrappedInput",
		"JSON output must not inject the unwrappedInput field used by text-mode rendering")
	s.NotContains(raw, "unwrappedResult",
		"JSON output must not inject the unwrappedResult field used by text-mode rendering")

	// Positive assertion: the raw event types still appear, and the JSON parses cleanly as
	// a history.History proto with the original Scheduled+Completed events for the system
	// Nexus operation.
	var hist historypb.History
	s.NoError(temporalcli.UnmarshalProtoJSONWithOptions([]byte(raw), &hist, false))
	var schedAttrs *historypb.NexusOperationScheduledEventAttributes
	var sawCompleted bool
	for _, ev := range hist.Events {
		if a := ev.GetNexusOperationScheduledEventAttributes(); a != nil {
			schedAttrs = a
		}
		if ev.GetNexusOperationCompletedEventAttributes() != nil {
			sawCompleted = true
		}
	}
	if schedAttrs == nil {
		s.FailNow("expected a NexusOperationScheduled event in JSON output")
	}
	s.True(sawCompleted, "expected a NexusOperationCompleted event in JSON output")
	// The raw scheduled attributes must still carry the system endpoint and operation name —
	// that's what replayers need to reconstruct the original command.
	s.Equal(temporalSystemNexusEndpointName, schedAttrs.Endpoint)
	s.Equal(workflowservicenexus.TemporalAPIWorkflowserviceV1WorkflowService.SignalWithStartWorkflowExecution.Name(), schedAttrs.Operation)
	s.Equal(workflowservicenexus.TemporalAPIWorkflowserviceV1WorkflowService.ServiceName, schedAttrs.Service)
	s.NotNil(schedAttrs.Input, "scheduled Input payload must survive untouched in JSON output")
}

// TestWorkflow_Show_UserEndpointNexusOperationDoesNotTransformTypeNames verifies the
// negative case: when a Nexus operation runs against a non-system, user-defined endpoint,
// `workflow show` must leave the event type names untransformed because the
// (endpoint, operation) pair is not registered in the global systemNexusOps map.
func (s *SharedServerSuite) TestWorkflow_Show_UserEndpointNexusOperationDoesNotTransformTypeNames() {
	handlerWorkflowID := uuid.NewString()
	endpointName := validEndpointName(s.T())

	// Workflow that waits to be canceled. Reused from the existing Nexus describe test.
	handlerWorkflow := func(ctx workflow.Context, input nexus.NoValue) (nexus.NoValue, error) {
		ctx.Done().Receive(ctx, nil)
		return nil, ctx.Err()
	}

	op := temporalnexus.NewWorkflowRunOperation("test-op", handlerWorkflow, func(ctx context.Context, _ nexus.NoValue, opts nexus.StartOperationOptions) (client.StartWorkflowOptions, error) {
		return client.StartWorkflowOptions{ID: handlerWorkflowID}, nil
	})
	service := nexus.NewService("test-service")
	s.NoError(service.Register(op))

	callerWorkflow := func(ctx workflow.Context) error {
		nc := workflow.NewNexusClient(endpointName, service.Name)
		fut := nc.ExecuteOperation(ctx, op, nil, workflow.NexusOperationOptions{})
		var exec workflow.NexusOperationExecution
		if err := fut.GetNexusOperationExecution().Get(ctx, &exec); err != nil {
			return err
		}
		// Block forever; the test only needs the Scheduled event to be present.
		ctx.Done().Receive(ctx, nil)
		return ctx.Err()
	}

	w := s.DevServer.StartDevWorker(s.Suite.T(), DevWorkerOptions{
		Workflows:     []any{handlerWorkflow, callerWorkflow},
		NexusServices: []*nexus.Service{service},
	})
	defer w.Stop()

	_, err := s.Client.OperatorService().CreateNexusEndpoint(s.Context, &operatorservice.CreateNexusEndpointRequest{
		Spec: &nexuspb.EndpointSpec{
			Name: endpointName,
			Target: &nexuspb.EndpointTarget{
				Variant: &nexuspb.EndpointTarget_Worker_{
					Worker: &nexuspb.EndpointTarget_Worker{
						Namespace: s.Namespace(),
						TaskQueue: w.Options.TaskQueue,
					},
				},
			},
		},
	})
	s.NoError(err)

	run, err := s.Client.ExecuteWorkflow(
		s.Context,
		client.StartWorkflowOptions{TaskQueue: w.Options.TaskQueue},
		callerWorkflow,
	)
	s.NoError(err)
	s.T().Cleanup(func() {
		_ = s.Client.TerminateWorkflow(context.Background(), run.GetID(), run.GetRunID(), "test cleanup")
		_ = s.Client.TerminateWorkflow(context.Background(), handlerWorkflowID, "", "test cleanup")
	})

	// Wait until the operation has been scheduled — we don't need it to complete.
	s.Eventually(func() bool {
		resp, derr := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
		if derr != nil {
			return false
		}
		return len(resp.PendingNexusOperations) > 0
	}, 30*time.Second, 100*time.Millisecond)

	// `workflow show` over a non-system Nexus operation must NOT transform names.
	res := s.Execute(
		"workflow", "show",
		"--address", s.Address(),
		"-w", run.GetID(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.Contains(out, "NexusOperationScheduled", "user-endpoint event type name should be preserved")
	s.NotContains(out, "SignalWithStartWorkflowExecutionScheduled", "user-endpoint event must not pick up a system-op unwrapped name")
}

type capturePageSizeServer struct {
	workflowservice.UnimplementedWorkflowServiceServer
	mu                sync.Mutex
	workflowPageSizes []int32
	archivedPageSizes []int32
	activityPageSizes []int32
	nexusOpPageSizes  []int32
}

func (s *capturePageSizeServer) GetSystemInfo(
	context.Context,
	*workflowservice.GetSystemInfoRequest,
) (*workflowservice.GetSystemInfoResponse, error) {
	return &workflowservice.GetSystemInfoResponse{
		Capabilities: &workflowservice.GetSystemInfoResponse_Capabilities{},
	}, nil
}

func (s *capturePageSizeServer) ListWorkflowExecutions(
	_ context.Context,
	req *workflowservice.ListWorkflowExecutionsRequest,
) (*workflowservice.ListWorkflowExecutionsResponse, error) {
	s.mu.Lock()
	s.workflowPageSizes = append(s.workflowPageSizes, req.GetPageSize())
	s.mu.Unlock()
	return &workflowservice.ListWorkflowExecutionsResponse{}, nil
}

func (s *capturePageSizeServer) ListArchivedWorkflowExecutions(
	_ context.Context,
	req *workflowservice.ListArchivedWorkflowExecutionsRequest,
) (*workflowservice.ListArchivedWorkflowExecutionsResponse, error) {
	s.mu.Lock()
	s.archivedPageSizes = append(s.archivedPageSizes, req.GetPageSize())
	s.mu.Unlock()
	return &workflowservice.ListArchivedWorkflowExecutionsResponse{}, nil
}

func (s *capturePageSizeServer) ListActivityExecutions(
	_ context.Context,
	req *workflowservice.ListActivityExecutionsRequest,
) (*workflowservice.ListActivityExecutionsResponse, error) {
	s.mu.Lock()
	s.activityPageSizes = append(s.activityPageSizes, req.GetPageSize())
	s.mu.Unlock()
	return &workflowservice.ListActivityExecutionsResponse{}, nil
}

func (s *capturePageSizeServer) ListNexusOperationExecutions(
	_ context.Context,
	req *workflowservice.ListNexusOperationExecutionsRequest,
) (*workflowservice.ListNexusOperationExecutionsResponse, error) {
	s.mu.Lock()
	s.nexusOpPageSizes = append(s.nexusOpPageSizes, req.GetPageSize())
	s.mu.Unlock()
	return &workflowservice.ListNexusOperationExecutionsResponse{}, nil
}

func TestListCommands_LimitBoundsPageSize(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer()
	capSrv := &capturePageSizeServer{}
	workflowservice.RegisterWorkflowServiceServer(srv, capSrv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	h := NewCommandHarness(t)
	addr := lis.Addr().String()

	for _, tc := range []struct {
		args []string
	}{
		{[]string{"workflow", "list", "--address", addr, "--limit", "3"}},
		{[]string{"workflow", "list", "--address", addr, "--limit", "3", "--page-size", "10"}},
		{[]string{"workflow", "list", "--address", addr, "--limit", "10", "--page-size", "4"}},
		{[]string{"workflow", "list", "--address", addr}},
		{[]string{"workflow", "list", "--address", addr, "--archived", "--limit", "5"}},
		{[]string{"activity", "list", "--address", addr, "--limit", "3"}},
		{[]string{"activity", "list", "--address", addr, "--limit", "3", "--page-size", "10"}},
		{[]string{"nexus", "operation", "list", "--address", addr, "--limit", "3"}},
		{[]string{"nexus", "operation", "list", "--address", addr, "--limit", "3", "--page-size", "10"}},
	} {
		res := h.Execute(tc.args...)
		require.NoError(t, res.Err, "args: %v", tc.args)
	}

	require.Equal(t, []int32{3, 3, 4, 0}, capSrv.workflowPageSizes)
	require.Equal(t, []int32{5}, capSrv.archivedPageSizes)
	require.Equal(t, []int32{3, 3}, capSrv.activityPageSizes)
	require.Equal(t, []int32{3, 3}, capSrv.nexusOpPageSizes)
}
