package temporalcli_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	activitypb "go.temporal.io/api/activity/v1"
	"go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/history/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	activityId string = "dev-activity-id"
	identity   string = "MyIdentity"
)

func (s *SharedServerSuite) TestActivity_Complete() {
	run := s.waitActivityStarted()
	wid := run.GetID()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", wid,
		"--input", "\"complete-activity-result\"",
		"--identity", identity,
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var actual string
	s.NoError(run.Get(s.Context, &actual))
	s.Equal("complete-activity-result", actual)

	started, completed, failed := s.getActivityEvents(wid, activityId)
	s.NotNil(started)
	s.Nil(failed)
	s.NotNil(completed)
	s.Equal("\"complete-activity-result\"", string(completed.Result.Payloads[0].GetData()))
	s.Equal(identity, completed.GetIdentity())
}

func (s *SharedServerSuite) TestActivity_Complete_UsingDeprecatedResult() {
	run := s.waitActivityStarted()
	wid := run.GetID()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", wid,
		"--result", "\"complete-activity-result\"",
		"--identity", identity,
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var actual string
	s.NoError(run.Get(s.Context, &actual))
	s.Equal("complete-activity-result", actual)

	started, completed, failed := s.getActivityEvents(wid, activityId)
	s.NotNil(started)
	s.Nil(failed)
	s.NotNil(completed)
	s.Equal("\"complete-activity-result\"", string(completed.Result.Payloads[0].GetData()))
	s.Equal(identity, completed.GetIdentity())
}

func (s *SharedServerSuite) TestActivity_Fail() {
	run := s.waitActivityStarted()
	wid := run.GetID()
	detail := "{\"myKey\": \"myValue\"}"
	reason := "MyReason"
	identity := "MyIdentity"
	res := s.Execute(
		"activity", "fail",
		"--activity-id", activityId,
		"--workflow-id", wid,
		"--run-id", run.GetRunID(),
		"--detail", detail,
		"--reason", reason,
		"--identity", identity,
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	err := run.Get(s.Context, nil)
	s.NotNil(err)

	started, completed, failed := s.getActivityEvents(wid, activityId)
	s.NotNil(started)
	s.Nil(completed)
	s.NotNil(failed)
	s.Equal(
		detail,
		string(failed.GetFailure().GetApplicationFailureInfo().GetDetails().Payloads[0].GetData()),
	)
	s.Equal(reason, failed.GetFailure().Message)
	s.Equal(identity, failed.GetIdentity())
}

func (s *SharedServerSuite) TestActivity_Complete_InvalidResult() {
	run := s.waitActivityStarted()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", run.GetID(),
		"--input", "{not json}",
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "is not valid JSON")

	started, completed, failed := s.getActivityEvents(run.GetID(), activityId)
	s.Nil(started)
	s.Nil(completed)
	s.Nil(failed)
}

func (s *SharedServerSuite) TestActivity_Complete_InvalidResult_UsingDeprecatedResult() {
	run := s.waitActivityStarted()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", run.GetID(),
		"--result", "{not json}",
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "is not valid JSON")

	started, completed, failed := s.getActivityEvents(run.GetID(), activityId)
	s.Nil(started)
	s.Nil(completed)
	s.Nil(failed)
}

func (s *SharedServerSuite) TestActivity_Complete_EmptyResult_InvalidResult_UsingDeprecatedResult() {
	run := s.waitActivityStarted()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", run.GetID(),
		"--result", "",
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "is not valid JSON")

	started, completed, failed := s.getActivityEvents(run.GetID(), activityId)
	s.Nil(started)
	s.Nil(completed)
	s.Nil(failed)
}

func (s *SharedServerSuite) TestActivity_Complete_InputFile() {
	run := s.waitActivityStarted()
	wid := run.GetID()
	inputFile := filepath.Join(s.T().TempDir(), "input.json")
	s.NoError(os.WriteFile(inputFile, []byte("\"complete-activity-result\""), 0o600))
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", wid,
		"--input-file", inputFile,
		"--identity", identity,
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var actual string
	s.NoError(run.Get(s.Context, &actual))
	s.Equal("complete-activity-result", actual)

	started, completed, failed := s.getActivityEvents(wid, activityId)
	s.NotNil(started)
	s.Nil(failed)
	s.NotNil(completed)
	s.Equal("\"complete-activity-result\"", string(completed.Result.Payloads[0].GetData()))
	s.Equal(identity, completed.GetIdentity())
}

func (s *SharedServerSuite) TestActivity_Complete_MultipleInputsWithMetadata() {
	run := s.waitActivityStarted()
	wid := run.GetID()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", wid,
		"-i", `{"foo": "bar"}`,
		"-i", `{"bar": "baz"}`,
		"--input-meta", "encoding=json/plain",
		"--input-meta", "messageType=foo",
		"--input-meta", "messageType=bar",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.NoError(run.Get(s.Context, nil))

	started, completed, failed := s.getActivityEvents(wid, activityId)
	s.NotNil(started)
	s.Nil(failed)
	s.NotNil(completed)
	payloads := completed.GetResult().GetPayloads()
	s.Len(payloads, 2)
	s.Equal(`{"foo": "bar"}`, string(payloads[0].GetData()))
	s.Equal(`{"bar": "baz"}`, string(payloads[1].GetData()))
	s.Equal("json/plain", string(payloads[0].Metadata["encoding"]))
	s.Equal("json/plain", string(payloads[1].Metadata["encoding"]))
	s.Equal("foo", string(payloads[0].Metadata["messageType"]))
	s.Equal("bar", string(payloads[1].Metadata["messageType"]))
}

func (s *SharedServerSuite) TestActivity_Complete_InputBase64() {
	run := s.waitActivityStarted()
	wid := run.GetID()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", wid,
		"--input", base64.StdEncoding.EncodeToString([]byte("complete-activity-result")),
		"--input-base64",
		"--input-meta", "encoding=binary/plain",
		"--identity", identity,
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var actual []byte
	s.NoError(run.Get(s.Context, &actual))
	s.Equal("complete-activity-result", string(actual))

	// Not using getActivityEvents because it requires json/plain encoding
	var completed *history.ActivityTaskCompletedEventAttributes
	iter := s.Client.GetWorkflowHistory(s.Context, wid, "", false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for iter.HasNext() {
		event, err := iter.Next()
		s.NoError(err)
		if attrs := event.GetActivityTaskCompletedEventAttributes(); attrs != nil {
			completed = attrs
		}
	}
	s.NotNil(completed)
	s.Equal("complete-activity-result", string(completed.Result.Payloads[0].GetData()))
	s.Equal("binary/plain", string(completed.Result.Payloads[0].Metadata["encoding"]))
	s.Equal(identity, completed.GetIdentity())
}

func (s *SharedServerSuite) TestActivity_Complete_InvalidResult_ResultAndInputRejected() {
	run := s.waitActivityStarted()
	for _, resultArgs := range [][]string{
		{"--result", "\"from-result\"", "--input", "\"from-input\""},
		{"--result", "\"from-result\"", "--input-file", "input.json"},
		{"--result", "", "--input", ""},
		{"--result", "", "--input-file", ""},
	} {
		args := append([]string{
			"activity", "complete",
			"--activity-id", activityId,
			"--workflow-id", run.GetID(),
			"--address", s.Address(),
		}, resultArgs...)
		res := s.Execute(args...)
		s.ErrorContains(res.Err, "--result cannot be used with --input or --input-file")
	}

	started, completed, failed := s.getActivityEvents(run.GetID(), activityId)
	s.Nil(started)
	s.Nil(completed)
	s.Nil(failed)
}

func (s *SharedServerSuite) TestActivity_Complete_EmptyInput() {
	run := s.waitActivityStarted()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", run.GetID(),
		"--input", "",
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "is not valid JSON")

	started, completed, failed := s.getActivityEvents(run.GetID(), activityId)
	s.Nil(started)
	s.Nil(completed)
	s.Nil(failed)
}

func (s *SharedServerSuite) TestActivity_Complete_EmptyInputFile() {
	run := s.waitActivityStarted()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", run.GetID(),
		"--input-file", "",
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "failed reading input file")

	started, completed, failed := s.getActivityEvents(run.GetID(), activityId)
	s.Nil(started)
	s.Nil(completed)
	s.Nil(failed)
}

func (s *SharedServerSuite) TestActivity_Complete_NoResultOrInput() {
	run := s.waitActivityStarted()
	res := s.Execute(
		"activity", "complete",
		"--activity-id", activityId,
		"--workflow-id", run.GetID(),
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "must set either --input or --input-file")

	started, completed, failed := s.getActivityEvents(run.GetID(), activityId)
	s.Nil(started)
	s.Nil(completed)
	s.Nil(failed)
}

func (s *SharedServerSuite) TestActivity_Fail_InvalidDetail() {
	run := s.waitActivityStarted()
	wid := run.GetID()
	res := s.Execute(
		"activity", "fail",
		"--activity-id", activityId,
		"--workflow-id", wid,
		"--detail", "{not json}",
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "is not valid JSON")

	started, completed, failed := s.getActivityEvents(wid, activityId)
	s.Nil(started)
	s.Nil(completed)
	s.Nil(failed)
}

func (s *SharedServerSuite) TestActivityOptionsUpdate_Accept() {
	run := s.waitActivityStarted()
	wid := run.GetID()

	res := s.Execute(
		"activity", "update-options",
		"--activity-id", activityId,
		"--workflow-id", wid,
		"--run-id", run.GetRunID(),
		"--identity", identity,
		"--task-queue", "new-task-queue",
		"--schedule-to-close-timeout", "60s",
		"--schedule-to-start-timeout", "5s",
		"--start-to-close-timeout", "10s",
		"--heartbeat-timeout", "20s",
		"--retry-initial-interval", "5s",
		"--retry-maximum-interval", "60s",
		"--retry-backoff-coefficient", "2",
		"--retry-maximum-attempts", "5",
		"--address", s.Address(),
	)

	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "ScheduleToCloseTimeout", "1m0s")
	s.ContainsOnSameLine(out, "ScheduleToStartTimeout", "5s")
	s.ContainsOnSameLine(out, "StartToCloseTimeout", "10s")
	s.ContainsOnSameLine(out, "HeartbeatTimeout", "10s")
	s.ContainsOnSameLine(out, "InitialInterval", "5s")
	s.ContainsOnSameLine(out, "MaximumInterval", "1m0s")
	s.ContainsOnSameLine(out, "BackoffCoefficient", "2")
	s.ContainsOnSameLine(out, "MaximumAttempts", "5")
}

func (s *SharedServerSuite) TestActivityOptionsUpdate_Partial() {
	run := s.waitActivityStarted()

	res := s.Execute(
		"activity", "update-options",
		"--activity-id", activityId,
		"--workflow-id", run.GetID(),
		"--run-id", run.GetRunID(),
		"--identity", identity,
		"--task-queue", "new-task-queue",
		"--schedule-to-close-timeout", "41s",
		"--schedule-to-start-timeout", "11s",
		"--retry-initial-interval", "4s",
		"--retry-maximum-attempts", "10",
		"--address", s.Address(),
	)

	s.NoError(res.Err)
	out := res.Stdout.String()

	// updated
	s.ContainsOnSameLine(out, "ScheduleToCloseTimeout", "41s")
	s.ContainsOnSameLine(out, "ScheduleToStartTimeout", "11s")
	s.ContainsOnSameLine(out, "StartToCloseTimeout", "10s")
	s.ContainsOnSameLine(out, "InitialInterval", "4s")
	s.ContainsOnSameLine(out, "MaximumAttempts", "10")

	// old value
	// note - this is a snapshot of current values
	// if this test fails, check the default values of activity options
	s.ContainsOnSameLine(out, "StartToCloseTimeout", "10s")
	s.ContainsOnSameLine(out, "HeartbeatTimeout", "0s")
	s.ContainsOnSameLine(out, "MaximumInterval", "1m40s")
	s.ContainsOnSameLine(out, "BackoffCoefficient", "2")
}

func (s *SharedServerSuite) TestActivityOptionsUpdate_BatchMatchAll() {
	run1 := s.waitActivityStarted()
	run2 := s.waitActivityStarted()
	query := fmt.Sprintf("WorkflowId = '%s' OR WorkflowId = '%s'", run1.GetID(), run2.GetID())

	// Wait for both Workflow Executions to be visible to the batch query.
	s.Eventually(func() bool {
		resp, err := s.Client.ListWorkflow(s.Context, &workflowservice.ListWorkflowExecutionsRequest{
			Query: query,
		})
		s.NoError(err)
		return len(resp.Executions) == 2
	}, 3*time.Second, 100*time.Millisecond)

	res := s.Execute(
		"activity", "update-options",
		"--query", query,
		"--task-queue", "batch-updated-task-queue",
		"--yes",
		"--address", s.Address(),
	)
	s.NoError(res.Err)

	for _, run := range []client.WorkflowRun{run1, run2} {
		s.Eventually(func() bool {
			resp, err := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
			s.NoError(err)
			return len(resp.GetPendingActivities()) == 1 &&
				resp.GetPendingActivities()[0].GetActivityOptions().GetTaskQueue().GetName() == "batch-updated-task-queue"
		}, 5*time.Second, 100*time.Millisecond)
	}
}

func sendActivityCommand(command string, run client.WorkflowRun, s *SharedServerSuite, extraArgs ...string) *CommandResult {
	args := []string{
		"activity", command,
		"--workflow-id", run.GetID(),
		"--run-id", run.GetRunID(),
		"--identity", identity,
		"--address", s.Address(),
	}

	args = append(args, extraArgs...)

	res := s.Execute(args...)
	return res
}

func (s *SharedServerSuite) TestActivityPauseUnpause() {
	run := s.waitActivityStarted()

	res := sendActivityCommand("pause", run, s, "--activity-id", activityId)
	s.NoError(res.Err)

	s.Eventually(func() bool {
		resp, err := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
		s.NoError(err)
		if resp.GetPendingActivities() == nil {
			return false
		}
		return len(resp.PendingActivities) > 0 && resp.PendingActivities[0].Paused
	}, 5*time.Second, 100*time.Millisecond)

	res = sendActivityCommand("unpause", run, s, "--activity-id", activityId)
	s.NoError(res.Err)

	s.Eventually(func() bool {
		resp, err := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
		s.NoError(err)
		if resp.GetPendingActivities() == nil {
			return false
		}
		return len(resp.PendingActivities) > 0 && !resp.PendingActivities[0].Paused
	}, 5*time.Second, 100*time.Millisecond)
}

func (s *SharedServerSuite) TestActivityCommandFailed_NoActivityId() {
	run := s.waitActivityStarted()

	// pause is single-operation only; its error names --activity-id (and the
	// optional --workflow-id/--run-id) but not --query.
	res := sendActivityCommand("pause", run, s)
	s.ErrorContains(res.Err, "must specify --activity-id")
	s.NotContains(res.Err.Error(), "--query")

	// unpause and reset support both single-operation and batch modes, so their
	// error names --activity-id and --query.
	for _, command := range []string{"unpause", "reset"} {
		res = sendActivityCommand(command, run, s)
		s.ErrorContains(res.Err, "must specify --activity-id")
		s.ErrorContains(res.Err, "--query")
	}
}

func (s *SharedServerSuite) TestActivityCommandFailed_BothWorkflowIdAndQuery() {
	run := s.waitActivityStarted()

	// unpause and reset support both single-workflow (--workflow-id) and batch
	// (--query) modes; providing both at once should fail.
	commands := []string{"unpause", "reset"}
	for _, command := range commands {
		res := s.Execute(
			"activity", command,
			"--workflow-id", run.GetID(),
			"--query", "WorkflowType='DevWorkflow'",
			"--address", s.Address(),
		)
		s.ErrorContains(res.Err, "cannot set query when workflow ID is set")
	}
}

func (s *SharedServerSuite) TestActivityReset() {
	run := s.waitActivityStarted()

	res := sendActivityCommand("reset", run, s, "--activity-id", activityId)
	s.NoError(res.Err)
	// make sure we receive a server response
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "ServerResponse", "true")

	// reset should fail because activity is not found
	res = sendActivityCommand("reset", run, s, "--activity-id", "fake_id")
	s.Error(res.Err)
	// make sure we receive a NotFound error from the server`
	var notFound *serviceerror.NotFound
	s.ErrorAs(res.Err, &notFound)
}

// Standalone (workflow-less) activity tests. These exercise CLI routing to the
// *ActivityExecution APIs: when no --workflow-id is set, the activity is
// targeted by --activity-id and --run-id and the server routes the request to
// standalone-activity handling.

func newStandaloneActivityID() string {
	return "standalone-activity-" + uuid.NewString()
}

func (s *SharedServerSuite) TestActivityStandalone_Pause() {
	handle, stopFailing := s.startStandaloneActivity(newStandaloneActivityID())
	defer stopFailing()

	res := s.Execute(
		"activity", "pause",
		"--activity-id", handle.GetID(),
		"--run-id", handle.GetRunID(),
		"--identity", identity,
		"--address", s.Address(),
	)
	s.NoError(res.Err)

	s.Eventually(func() bool {
		return s.standaloneActivityRunState(handle) == enums.PENDING_ACTIVITY_STATE_PAUSED
	}, 10*time.Second, 100*time.Millisecond)
}

func (s *SharedServerSuite) TestActivityStandalone_Unpause() {
	handle, stopFailing := s.startStandaloneActivity(newStandaloneActivityID())
	defer stopFailing()

	res := s.Execute(
		"activity", "pause",
		"--activity-id", handle.GetID(),
		"--run-id", handle.GetRunID(),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.Eventually(func() bool {
		return s.standaloneActivityRunState(handle) == enums.PENDING_ACTIVITY_STATE_PAUSED
	}, 10*time.Second, 100*time.Millisecond)

	res = s.Execute(
		"activity", "unpause",
		"--activity-id", handle.GetID(),
		"--run-id", handle.GetRunID(),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.Eventually(func() bool {
		return s.standaloneActivityRunState(handle) != enums.PENDING_ACTIVITY_STATE_PAUSED
	}, 10*time.Second, 100*time.Millisecond)
}

func (s *SharedServerSuite) TestActivityStandalone_Reset() {
	handle, stopFailing := s.startStandaloneActivity(newStandaloneActivityID())
	defer stopFailing()

	res := s.Execute(
		"activity", "reset",
		"--activity-id", handle.GetID(),
		"--run-id", handle.GetRunID(),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.ContainsOnSameLine(res.Stdout.String(), "ServerResponse", "true")

	// Targeting a missing standalone activity surfaces the server's NotFound.
	res = s.Execute(
		"activity", "reset",
		"--activity-id", "fake-standalone-id",
		"--run-id", handle.GetRunID(),
		"--address", s.Address(),
	)
	s.Error(res.Err)
	var notFound *serviceerror.NotFound
	s.ErrorAs(res.Err, &notFound)
}

func (s *SharedServerSuite) TestActivityStandalone_UpdateOptions() {
	handle, stopFailing := s.startStandaloneActivity(newStandaloneActivityID())
	defer stopFailing()

	res := s.Execute(
		"activity", "update-options",
		"--activity-id", handle.GetID(),
		"--run-id", handle.GetRunID(),
		"--identity", identity,
		"--schedule-to-close-timeout", "60s",
		"--start-to-close-timeout", "10s",
		"--retry-initial-interval", "5s",
		"--retry-maximum-interval", "10s",
		"--retry-maximum-attempts", "5",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "ScheduleToCloseTimeout", "1m0s")
	s.ContainsOnSameLine(out, "StartToCloseTimeout", "10s")
	s.ContainsOnSameLine(out, "InitialInterval", "5s")
	s.ContainsOnSameLine(out, "MaximumInterval", "10s")
	s.ContainsOnSameLine(out, "MaximumAttempts", "5")
}

func (s *SharedServerSuite) TestActivityStandalone_UpdateOptions_StartDelay() {
	var started atomic.Bool
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		started.Store(true)
		return nil, nil
	})

	handle, err := s.Client.ExecuteActivity(
		s.Context,
		client.StartActivityOptions{
			ID:                  newStandaloneActivityID(),
			TaskQueue:           s.Worker().Options.TaskQueue,
			StartToCloseTimeout: time.Minute,
			StartDelay:          15 * time.Second,
		},
		"DevActivity",
		"input",
	)
	s.NoError(err)

	res := s.Execute(
		"activity", "pause",
		"--activity-id", handle.GetID(),
		"--run-id", handle.GetRunID(),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.Eventually(func() bool {
		return s.standaloneActivityRunState(handle) == enums.PENDING_ACTIVITY_STATE_PAUSED
	}, 10*time.Second, 100*time.Millisecond)

	res = s.Execute(
		"activity", "update-options",
		"--activity-id", handle.GetID(),
		"--run-id", handle.GetRunID(),
		"--start-delay", "0s",
		"--address", s.Address(),
	)
	s.NoError(res.Err)

	res = s.Execute(
		"activity", "unpause",
		"--activity-id", handle.GetID(),
		"--run-id", handle.GetRunID(),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.Eventually(started.Load, 2*time.Second, 100*time.Millisecond)
}

func (s *SharedServerSuite) TestActivityUpdateOptions_StartDelayRejectedForWorkflowActivity() {
	res := s.Execute(
		"activity", "update-options",
		"--activity-id", activityId,
		"--workflow-id", "anything",
		"--start-delay", "30s",
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "--start-delay")
	s.ErrorContains(res.Err, "--workflow-id")

	res = s.Execute(
		"activity", "update-options",
		"--query", "anything",
		"--start-delay", "30s",
		"--yes",
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "--start-delay")
	s.ErrorContains(res.Err, "--query")
}

func (s *SharedServerSuite) TestActivityStandalone_PauseByActivityIdOnly() {
	handle, stopFailing := s.startStandaloneActivity(newStandaloneActivityID())
	defer stopFailing()

	// Without --run-id, the command targets the latest run of the Activity ID.
	res := s.Execute(
		"activity", "pause",
		"--activity-id", handle.GetID(),
		"--address", s.Address(),
	)
	s.NoError(res.Err)

	s.Eventually(func() bool {
		return s.standaloneActivityRunState(handle) == enums.PENDING_ACTIVITY_STATE_PAUSED
	}, 10*time.Second, 100*time.Millisecond)
}

func (s *SharedServerSuite) TestActivityStandalone_RequiresActivityId() {
	// With neither --activity-id nor --query, every operation is an error, and
	// the message tells the user how to retarget: it names --activity-id and the
	// optional --workflow-id/--run-id, plus --query for the batch-capable
	// operations (pause has no --query mode).
	for _, command := range []string{"pause", "unpause", "reset", "update-options"} {
		res := s.Execute(
			"activity", command,
			"--address", s.Address(),
		)
		s.Error(res.Err, "command %q should require --activity-id", command)
		s.ErrorContains(res.Err, "--activity-id")
		s.ErrorContains(res.Err, "--workflow-id")
		s.ErrorContains(res.Err, "--run-id")
		if command == "pause" {
			s.NotContains(res.Err.Error(), "--query")
		} else {
			s.ErrorContains(res.Err, "--query")
		}
	}
}

// startStandaloneActivity starts a standalone (workflow-less) activity that
// fails and retries indefinitely, so it stays pending and can be paused, reset,
// or updated cleanly. It waits for the activity to be picked up and returns the
// handle plus a function that lets the activity complete (used for cleanup).
func (s *SharedServerSuite) startStandaloneActivity(actID string) (client.ActivityHandle, func()) {
	var failActivity atomic.Bool
	failActivity.Store(true)
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		if failActivity.Load() {
			return nil, fmt.Errorf("standalone activity failing on purpose")
		}
		return nil, nil
	})
	handle, err := s.Client.ExecuteActivity(
		s.Context,
		client.StartActivityOptions{
			ID:                  actID,
			TaskQueue:           s.Worker().Options.TaskQueue,
			StartToCloseTimeout: time.Minute,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval: time.Second,
				MaximumInterval: time.Second,
			},
		},
		"DevActivity",
		"input",
	)
	s.NoError(err)
	s.Eventually(func() bool {
		desc, err := handle.Describe(s.Context, client.DescribeActivityOptions{})
		s.NoError(err)
		return desc.Attempt >= 1
	}, 10*time.Second, 100*time.Millisecond)
	return handle, func() { failActivity.Store(false) }
}

func (s *SharedServerSuite) standaloneActivityRunState(handle client.ActivityHandle) enums.PendingActivityState {
	desc, err := handle.Describe(s.Context, client.DescribeActivityOptions{})
	s.NoError(err)
	return desc.RunState
}

// TestActivityInvalidTargeting covers every invalid row of the activity
// single-operation targeting matrix, across all of the operations that share
// it. A single operation needs --activity-id plus either --workflow-id or
// --run-id, and --query is mutually exclusive with both --workflow-id and
// --run-id, so each of these combinations is rejected.
//
// reset/unpause/update-options reject the --query combinations as targeting
// errors. pause has no --query flag, so it rejects them as unknown-flag errors;
// either way the combination is rejected, which is the behavior under test.
func (s *SharedServerSuite) TestActivityInvalidTargeting() {
	const q = "WorkflowType='DevWorkflow'"
	cases := []struct {
		name       string
		activityID string
		workflowID string
		runID      string
		query      string
	}{
		{name: "nothing set"},
		{name: "run-id only", runID: "r-id"},
		{name: "run-id and query", runID: "r-id", query: q},
		{name: "workflow-id only", workflowID: "w-id"},
		{name: "workflow-id and query", workflowID: "w-id", query: q},
		{name: "workflow-id and run-id, no activity-id", workflowID: "w-id", runID: "r-id"},
		{name: "workflow-id, run-id, and query", workflowID: "w-id", runID: "r-id", query: q},
		{name: "activity-id and query", activityID: "a-id", query: q},
		{name: "activity-id, run-id, and query", activityID: "a-id", runID: "r-id", query: q},
		{name: "activity-id, workflow-id, and query", activityID: "a-id", workflowID: "w-id", query: q},
		{name: "all flags set", activityID: "a-id", workflowID: "w-id", runID: "r-id", query: q},
	}
	for _, command := range []string{"pause", "unpause", "reset", "update-options"} {
		for _, tc := range cases {
			args := []string{"activity", command, "--address", s.Address()}
			if tc.activityID != "" {
				args = append(args, "--activity-id", tc.activityID)
			}
			if tc.workflowID != "" {
				args = append(args, "--workflow-id", tc.workflowID)
			}
			if tc.runID != "" {
				args = append(args, "--run-id", tc.runID)
			}
			if tc.query != "" {
				args = append(args, "--query", tc.query)
			}
			res := s.Execute(args...)
			s.Error(res.Err, "command %q case %q should be invalid", command, tc.name)
		}
	}
}

// TestActivityReset_WorkflowActivityLatestRun covers --activity-id +
// --workflow-id with no --run-id: a specific activity in the workflow's latest
// run.
func (s *SharedServerSuite) TestActivityReset_WorkflowActivityLatestRun() {
	run := s.waitActivityStarted()

	res := s.Execute(
		"activity", "reset",
		"--activity-id", activityId,
		"--workflow-id", run.GetID(),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.ContainsOnSameLine(res.Stdout.String(), "ServerResponse", "true")
}

// TestActivityIdWithQueryRejected covers --activity-id + --query for every
// batch-capable operation: the flags are mutually exclusive (single-Activity
// vs. batch targeting), so the command is rejected before any RPC and no batch
// is started. --yes is passed so that, absent the up-front validation, the
// batch confirmation prompt would be auto-accepted and a batch would fire —
// which is exactly the footgun being guarded against.
func (s *SharedServerSuite) TestActivityIdWithQueryRejected() {
	run := s.waitActivityStarted()

	var startedBatch atomic.Bool
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			if _, ok := req.(*workflowservice.StartBatchOperationRequest); ok {
				startedBatch.Store(true)
			}
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	for _, command := range []string{"unpause", "reset", "update-options"} {
		startedBatch.Store(false)
		res := s.Execute(
			"activity", command,
			"--activity-id", "some-activity-id",
			"--query", fmt.Sprintf("WorkflowId = '%s'", run.GetID()),
			"--yes",
			"--address", s.Address(),
		)
		s.Error(res.Err, "command %q should reject --activity-id with --query", command)
		s.ErrorContains(res.Err, "--query")
		s.False(startedBatch.Load(), "command %q should not start a batch", command)
	}
}

// TestActivityReset_ClearHeartbeatDetailsFlag asserts --clear-heartbeat-details
// maps onto the request's ResetHeartbeat field for a single activity, and that
// heartbeat details are left alone when the flag is absent.
func (s *SharedServerSuite) TestActivityReset_ClearHeartbeatDetailsFlag() {
	run := s.waitActivityStarted()

	var lastRequestLock sync.Mutex
	var resetRequest *workflowservice.ResetActivityExecutionRequest
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			lastRequestLock.Lock()
			if r, ok := req.(*workflowservice.ResetActivityExecutionRequest); ok {
				resetRequest = r
			}
			lastRequestLock.Unlock()
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	tests := []struct {
		name     string
		extra    []string
		expected bool
	}{
		{name: "flag omitted", expected: false},
		{name: "flag set", extra: []string{"--clear-heartbeat-details"}, expected: true},
	}
	for _, tc := range tests {
		lastRequestLock.Lock()
		resetRequest = nil
		lastRequestLock.Unlock()

		args := append([]string{"--activity-id", activityId}, tc.extra...)
		res := sendActivityCommand("reset", run, s, args...)
		s.NoError(res.Err, tc.name)

		lastRequestLock.Lock()
		req := resetRequest
		lastRequestLock.Unlock()
		s.NotNil(req, tc.name)
		s.Equal(tc.expected, req.GetResetHeartbeat(), tc.name)
	}
}

// TestActivityReset_ClearHeartbeatDetailsFlagBatch is the batch (--query)
// counterpart: the flag drives ResetHeartbeat on the batch operation, which is
// false unless asked for.
func (s *SharedServerSuite) TestActivityReset_ClearHeartbeatDetailsFlagBatch() {
	run := s.waitActivityStarted()

	var lastRequestLock sync.Mutex
	var startBatchRequest *workflowservice.StartBatchOperationRequest
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			lastRequestLock.Lock()
			if r, ok := req.(*workflowservice.StartBatchOperationRequest); ok {
				startBatchRequest = r
			}
			lastRequestLock.Unlock()
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	tests := []struct {
		name     string
		extra    []string
		expected bool
	}{
		{name: "flag omitted", expected: false},
		{name: "flag set", extra: []string{"--clear-heartbeat-details"}, expected: true},
	}
	for _, tc := range tests {
		lastRequestLock.Lock()
		startBatchRequest = nil
		lastRequestLock.Unlock()

		args := []string{
			"activity", "reset",
			"--query", fmt.Sprintf("WorkflowId = '%s'", run.GetID()),
			"--yes",
			"--address", s.Address(),
		}
		res := s.Execute(append(args, tc.extra...)...)
		s.NoError(res.Err, tc.name)

		lastRequestLock.Lock()
		req := startBatchRequest
		lastRequestLock.Unlock()
		s.NotNil(req, tc.name)
		s.Equal(tc.expected, req.GetResetActivitiesOperation().GetResetHeartbeat(), tc.name)
	}
}

// TestActivityReset_ClearHeartbeatDetailsEffect checks the end-to-end effect on
// the server: the recorded heartbeat details survive a plain reset and are gone
// after a reset with --clear-heartbeat-details.
func (s *SharedServerSuite) TestActivityReset_ClearHeartbeatDetailsEffect() {
	var recordHeartbeat atomic.Bool
	recordHeartbeat.Store(true)
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		// Only the first attempt records heartbeat details; later attempts fail
		// without heartbeating, so nothing re-populates what a reset clears.
		if recordHeartbeat.Load() {
			activity.RecordHeartbeat(ctx, "heartbeat-details")
		}
		return nil, fmt.Errorf("intentional failure to keep the activity retrying")
	})
	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		// A long retry interval parks the activity in retry backoff, where a
		// reset applies immediately.
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			ActivityID:          activityId,
			StartToCloseTimeout: 1 * time.Minute,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval: 30 * time.Second,
				MaximumAttempts: 0,
			},
		})
		var res any
		err := workflow.ExecuteActivity(ctx, DevActivity).Get(ctx, &res)
		return res, err
	})

	run := waitWorkflowStarted(s)
	s.Eventually(func() bool {
		return len(s.pendingActivityHeartbeatDetails(run)) > 0
	}, 10*time.Second, 200*time.Millisecond, "activity should have recorded heartbeat details")
	recordHeartbeat.Store(false)

	// Without the flag, the reset leaves the heartbeat details in place.
	res := sendActivityCommand("reset", run, s, "--activity-id", activityId)
	s.NoError(res.Err)
	s.Never(func() bool {
		return len(s.pendingActivityHeartbeatDetails(run)) == 0
	}, 2*time.Second, 200*time.Millisecond, "heartbeat details should survive a plain reset")

	// With the flag, they are cleared.
	res = sendActivityCommand("reset", run, s, "--activity-id", activityId, "--clear-heartbeat-details")
	s.NoError(res.Err)
	s.Eventually(func() bool {
		return len(s.pendingActivityHeartbeatDetails(run)) == 0
	}, 10*time.Second, 200*time.Millisecond, "--clear-heartbeat-details should clear the heartbeat details")
}

// Test helpers

func (s *SharedServerSuite) pendingActivityHeartbeatDetails(run client.WorkflowRun) []*common.Payload {
	resp, err := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
	s.NoError(err)
	for _, act := range resp.GetPendingActivities() {
		if act.GetActivityId() == activityId {
			return act.GetHeartbeatDetails().GetPayloads()
		}
	}
	return nil
}

func (s *SharedServerSuite) waitActivityStarted() client.WorkflowRun {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		time.Sleep(0xFFFF * time.Hour)
		return nil, nil
	})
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
		return len(resp.PendingActivities) > 0
	}, 5*time.Second, 100*time.Millisecond)
	return run
}

func waitWorkflowStarted(s *SharedServerSuite) client.WorkflowRun {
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
		return len(resp.PendingActivities) > 0
	}, 5*time.Second, 100*time.Millisecond)
	return run
}

func (s *SharedServerSuite) getActivityEvents(workflowID, activityID string) (
	started *history.ActivityTaskStartedEventAttributes,
	completed *history.ActivityTaskCompletedEventAttributes,
	failed *history.ActivityTaskFailedEventAttributes,
) {
	iter := s.Client.GetWorkflowHistory(s.Context, workflowID, "", false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for iter.HasNext() {
		event, err := iter.Next()
		s.NoError(err)
		if attrs := event.GetActivityTaskStartedEventAttributes(); attrs != nil {
			started = attrs
		} else if attrs := event.GetActivityTaskCompletedEventAttributes(); attrs != nil {
			completed = attrs
			s.Equal("json/plain", string(completed.Result.Payloads[0].Metadata["encoding"]))
		} else if attrs := event.GetActivityTaskFailedEventAttributes(); attrs != nil {
			failed = attrs
		}
	}
	return started, completed, failed
}

func checkActivitiesRunning(s *SharedServerSuite, run client.WorkflowRun) {
	s.Eventually(func() bool {
		resp, err := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
		s.NoError(err)
		return len(resp.GetPendingActivities()) > 0
	}, 5*time.Second, 200*time.Millisecond)
}

func checkActivitiesPaused(s *SharedServerSuite, run client.WorkflowRun) {
	s.Eventually(func() bool {
		resp, err := s.Client.DescribeWorkflowExecution(s.Context, run.GetID(), run.GetRunID())
		s.NoError(err)
		if resp.GetPendingActivities() == nil {
			return false
		}
		return len(resp.GetPendingActivities()) > 0 && resp.GetPendingActivities()[0].Paused
	}, 5*time.Second, 200*time.Millisecond)
}

func (s *SharedServerSuite) TestUnpauseActivity_BatchSuccess() {
	var failActivity atomic.Bool
	failActivity.Store(true)
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		if failActivity.Load() {
			return nil, fmt.Errorf("update workflow received non-float input")
		}
		return nil, nil
	})

	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		// override the activity options to allow activity to constantly fail
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			ActivityID:          activityId,
			StartToCloseTimeout: 1 * time.Minute,
			RetryPolicy: &temporal.RetryPolicy{
				MaximumAttempts: 0,
			},
		})
		var res any
		err := workflow.ExecuteActivity(ctx, DevActivity).Get(ctx, &res)
		return res, err
	})

	run1 := waitWorkflowStarted(s)
	run2 := waitWorkflowStarted(s)

	// Wait for all to appear in list
	query := fmt.Sprintf("WorkflowId = '%s' OR WorkflowId = '%s'", run1.GetID(), run2.GetID())
	s.Eventually(func() bool {
		resp, err := s.Client.ListWorkflow(s.Context, &workflowservice.ListWorkflowExecutionsRequest{
			Query: query,
		})
		s.NoError(err)
		return len(resp.Executions) == 2
	}, 3*time.Second, 100*time.Millisecond)

	// Pause the activities
	res := sendActivityCommand("pause", run1, s, "--activity-id", activityId)
	s.NoError(res.Err)
	res = sendActivityCommand("pause", run2, s, "--activity-id", activityId)
	s.NoError(res.Err)

	// wait for activities to be paused
	checkActivitiesPaused(s, run1)
	checkActivitiesPaused(s, run2)

	var lastRequestLock sync.Mutex
	var startBatchRequest *workflowservice.StartBatchOperationRequest
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			lastRequestLock.Lock()
			if r, ok := req.(*workflowservice.StartBatchOperationRequest); ok {
				startBatchRequest = r
			}
			lastRequestLock.Unlock()
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	// Send batch activity unpause
	cmdRes := s.Execute("activity", "unpause",
		"--rps", "1",
		"--address", s.Address(),
		"--query", query,
		"--reason", "unpause-test",
		"--yes",
	)
	s.NoError(cmdRes.Err)
	s.NotEmpty(startBatchRequest.JobId)

	// check activities are running
	checkActivitiesRunning(s, run1)
	checkActivitiesRunning(s, run2)

	// unblock the activities to let them finish
	failActivity.Store(false)
}

func (s *SharedServerSuite) TestResetActivity_BatchSuccess() {
	var failActivity atomic.Bool
	failActivity.Store(true)
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		if failActivity.Load() {
			return nil, fmt.Errorf("update workflow received non-float input")
		}
		return nil, nil
	})

	s.Worker().OnDevWorkflow(func(ctx workflow.Context, a any) (any, error) {
		// override the activity options to allow activity to constantly fail
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			ActivityID:          activityId,
			StartToCloseTimeout: 1 * time.Minute,
			RetryPolicy: &temporal.RetryPolicy{
				MaximumAttempts: 0,
			},
		})
		var res any
		err := workflow.ExecuteActivity(ctx, DevActivity).Get(ctx, &res)
		return res, err
	})

	run1 := waitWorkflowStarted(s)
	run2 := waitWorkflowStarted(s)

	// Wait for all to appear in list
	query := fmt.Sprintf("WorkflowId = '%s' OR WorkflowId = '%s'", run1.GetID(), run2.GetID())
	s.Eventually(func() bool {
		resp, err := s.Client.ListWorkflow(s.Context, &workflowservice.ListWorkflowExecutionsRequest{
			Query: query,
		})
		s.NoError(err)
		return len(resp.Executions) == 2
	}, 3*time.Second, 100*time.Millisecond)

	// Pause the activities
	res := sendActivityCommand("pause", run1, s, "--activity-id", activityId)
	s.NoError(res.Err)
	res = sendActivityCommand("pause", run2, s, "--activity-id", activityId)
	s.NoError(res.Err)

	// wait for activities to be paused
	checkActivitiesPaused(s, run1)
	checkActivitiesPaused(s, run2)

	var lastRequestLock sync.Mutex
	var startBatchRequest *workflowservice.StartBatchOperationRequest
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			lastRequestLock.Lock()
			if r, ok := req.(*workflowservice.StartBatchOperationRequest); ok {
				startBatchRequest = r
			}
			lastRequestLock.Unlock()
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	// Send reset activity unpause
	cmdRes := s.Execute("activity", "reset",
		"--rps", "1",
		"--address", s.Address(),
		"--query", query,
		"--reason", "unpause-test",
		"--yes",
	)
	s.NoError(cmdRes.Err)
	s.NotEmpty(startBatchRequest.JobId)

	// check activities are running
	checkActivitiesRunning(s, run1)
	checkActivitiesRunning(s, run2)

	// unblock the activities to let them finish
	failActivity.Store(false)
}

func (s *SharedServerSuite) TestActivity_Start() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return "start-result", nil
	})

	res := s.Execute(
		"activity", "start",
		"--activity-id", "start-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.Contains(out, "Running execution:")
	s.ContainsOnSameLine(out, "ActivityId", "start-test")
	s.Contains(out, "RunId")
	s.ContainsOnSameLine(out, "Namespace", "default")

	// JSON
	res = s.Execute(
		"activity", "start",
		"-o", "json",
		"--activity-id", "start-test-json",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Equal("start-test-json", jsonOut["activityId"])
	s.NotEmpty(jsonOut["runId"])
	s.Equal("default", jsonOut["namespace"])
}

func (s *SharedServerSuite) TestActivity_Start_With_Headers() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return nil, nil
	})

	var capturedHeader *workflowservice.StartActivityExecutionRequest
	var mu sync.Mutex
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			if startReq, ok := req.(*workflowservice.StartActivityExecutionRequest); ok {
				mu.Lock()
				capturedHeader = startReq
				mu.Unlock()
			}
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	res := s.Execute(
		"activity", "start",
		"--activity-id", "header-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--headers", "id=123",
		"--address", s.Address(),
	)
	s.NoError(res.Err)

	mu.Lock()
	defer mu.Unlock()
	s.NotNil(capturedHeader)
	payload := capturedHeader.Header.Fields["id"]
	s.NotNil(payload)
	var val int
	s.NoError(converter.GetDefaultDataConverter().FromPayload(payload, &val))
	s.Equal(123, val)
}

func (s *SharedServerSuite) TestActivity_Start_StartDelay() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return nil, nil
	})

	var capturedRequest *workflowservice.StartActivityExecutionRequest
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			if startReq, ok := req.(*workflowservice.StartActivityExecutionRequest); ok {
				capturedRequest = startReq
			}
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	res := s.Execute(
		"activity", "start",
		"--activity-id", "start-delay-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--start-delay", "2s",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.Equal(2*time.Second, capturedRequest.GetStartDelay().AsDuration())
}

func (s *SharedServerSuite) TestActivity_Execute_Success() {
	var receivedInput any
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		receivedInput = a
		return map[string]string{"foo": "bar"}, nil
	})

	// Text
	res := s.Execute(
		"activity", "execute",
		"--activity-id", "exec-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"-i", `"my-input"`,
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.Contains(out, "Running execution:")
	s.ContainsOnSameLine(out, "ActivityId", "exec-test")
	s.Contains(out, "Results:")
	s.ContainsOnSameLine(out, "Status", "COMPLETED")
	s.ContainsOnSameLine(out, "Result", `{"foo":"bar"}`)
	s.Equal("my-input", receivedInput)

	// JSON
	res = s.Execute(
		"activity", "execute",
		"-o", "json",
		"--activity-id", "exec-json-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Equal("exec-json-test", jsonOut["activityId"])
	s.NotEmpty(jsonOut["runId"])
	s.Equal("COMPLETED", jsonOut["status"])
	s.Equal(map[string]any{"foo": "bar"}, jsonOut["result"])
}

func (s *SharedServerSuite) TestActivity_Execute_Failure() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return nil, fmt.Errorf("intentional failure")
	})

	// Text
	res := s.Execute(
		"activity", "execute",
		"--activity-id", "exec-fail-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--retry-maximum-attempts", "1",
		"--address", s.Address(),
	)
	s.ErrorContains(res.Err, "activity failed")
	out := res.Stdout.String()
	s.Contains(out, "Running execution:")
	s.Contains(out, "Results:")
	s.Contains(out, "FAILED")
	s.Contains(out, "intentional failure")

	// JSON
	res = s.Execute(
		"activity", "execute",
		"-o", "json",
		"--activity-id", "exec-fail-json-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--retry-maximum-attempts", "1",
		"--address", s.Address(),
	)
	s.Error(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Equal("exec-fail-json-test", jsonOut["activityId"])
	s.NotEmpty(jsonOut["runId"])
	s.Equal("FAILED", jsonOut["status"])
	failureObj, ok := jsonOut["failure"].(map[string]any)
	s.True(ok, "failure should be a structured object, got: %T", jsonOut["failure"])
	s.Contains(failureObj["message"], "intentional failure")
	s.NotNil(failureObj["applicationFailureInfo"])
}

func (s *SharedServerSuite) TestActivity_Execute_NoJsonShorthandPayloads() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return map[string]string{"key": "val"}, nil
	})

	// With shorthand (default): result is decoded
	res := s.Execute(
		"activity", "execute",
		"-o", "json",
		"--activity-id", "shorthand-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Equal(map[string]any{"key": "val"}, jsonOut["result"])

	// Without shorthand: result should be raw payloads with metadata/data
	res = s.Execute(
		"activity", "execute",
		"-o", "json",
		"--no-json-shorthand-payloads",
		"--activity-id", "no-shorthand-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	resultMap, ok := jsonOut["result"].(map[string]any)
	s.True(ok, "result should be a payloads object, got: %T", jsonOut["result"])
	payloads, ok := resultMap["payloads"].([]any)
	s.True(ok, "result should have payloads array")
	s.Len(payloads, 1)
	payload := payloads[0].(map[string]any)
	s.NotNil(payload["metadata"])
	s.NotNil(payload["data"])
}

func (s *SharedServerSuite) TestActivity_Execute_RetriesOnEmptyPollResponse() {
	// Activity sleeps longer than the server's activity.longPollTimeout (2s),
	// forcing at least one empty poll response before the result arrives.
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		time.Sleep(3 * time.Second)
		return "standalone-result", nil
	})

	res := s.Execute(
		"activity", "execute",
		"--activity-id", "poll-retry-test",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.Contains(res.Stdout.String(), "standalone-result")
}

// startActivity starts an activity via the CLI and returns
// the parsed JSON response containing activityId and runId.
func (s *SharedServerSuite) startActivity(activityID string, extraArgs ...string) map[string]any {
	args := []string{
		"activity", "start",
		"-o", "json",
		"--activity-id", activityID,
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--address", s.Address(),
	}
	args = append(args, extraArgs...)
	res := s.Execute(args...)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	return jsonOut
}

func (s *SharedServerSuite) TestActivity_Result() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return "result-value", nil
	})

	started := s.startActivity("result-test")

	res := s.Execute(
		"activity", "result",
		"--activity-id", "result-test",
		"--run-id", started["runId"].(string),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.Contains(res.Stdout.String(), "result-value")

	// JSON output without --run-id
	res = s.Execute(
		"activity", "result",
		"-o", "json",
		"--activity-id", "result-test",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	s.Equal("COMPLETED", jsonOut["status"])
	s.Equal("result-test", jsonOut["activityId"])
	s.Equal("result-value", jsonOut["result"])
}

func (s *SharedServerSuite) TestActivity_Result_NotFound() {
	res := s.Execute(
		"activity", "result",
		"--activity-id", "nonexistent-activity-id",
		"--address", s.Address(),
	)
	s.Error(res.Err)
	s.Contains(res.Err.Error(), "not found")
	s.NotContains(res.Stdout.String(), "FAILED")
}

func (s *SharedServerSuite) TestActivity_Describe() {
	activityStarted := make(chan struct{})
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		close(activityStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	started := s.startActivity("describe-test",
		"--schedule-to-close-timeout", "300s",
		"--schedule-to-start-timeout", "60s",
		"--heartbeat-timeout", "15s",
		"--retry-maximum-attempts", "5",
		"--retry-initial-interval", "2s",
		"--retry-backoff-coefficient", "3",
		"--retry-maximum-interval", "120s",
		"--search-attribute", `CustomKeywordField="describe"`,
		"--priority-key", "2",
		"--fairness-key", "tenant-a",
		"--fairness-weight", "4.5",
	)
	runID := started["runId"].(string)
	<-activityStarted

	var requestLock sync.Mutex
	var describeRequest *workflowservice.DescribeActivityExecutionRequest
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			requestLock.Lock()
			if r, ok := req.(*workflowservice.DescribeActivityExecutionRequest); ok {
				describeRequest = r
			}
			requestLock.Unlock()
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)
	assertDescribeRequest := func(t *testing.T, includeInspectionPayloads bool) {
		requestLock.Lock()
		req := describeRequest
		describeRequest = nil
		requestLock.Unlock()
		require.NotNil(t, req)
		require.Equal(t, includeInspectionPayloads, req.GetIncludeInput())
		require.Equal(t, includeInspectionPayloads, req.GetIncludeOutcome())
		require.Equal(t, includeInspectionPayloads, req.GetIncludeHeartbeatDetails())
		require.True(t, req.GetIncludeLastFailure())
	}

	s.T().Run("text", func(t *testing.T) {
		res := s.Execute(
			"activity", "describe",
			"--activity-id", "describe-test",
			"--run-id", runID,
			"--address", s.Address(),
		)
		require.NoError(t, res.Err)
		out := res.Stdout.String()
		require.NoError(t, AssertContainsOnSameLine(out, "ActivityId", "describe-test"))
		require.NoError(t, AssertContainsOnSameLine(out, "Type", "DevActivity"))
		require.NoError(t, AssertContainsOnSameLine(out, "Status", "Running"))
		require.NoError(t, AssertContainsOnSameLine(out, "Namespace", "default"))
		require.NoError(t, AssertContainsOnSameLine(out, "TaskQueue", s.Worker().Options.TaskQueue))
		require.NoError(t, AssertContainsOnSameLine(out, "PriorityKey", "2"))
		require.NoError(t, AssertContainsOnSameLine(out, "FairnessKey", "tenant-a"))
		require.NoError(t, AssertContainsOnSameLine(out, "FairnessWeight", "4.5"))
		require.NoError(t, AssertContainsOnSameLine(out, "StartToCloseTimeout", "30s"))
		require.NoError(t, AssertContainsOnSameLine(out, "ScheduleToCloseTimeout", "5m0s"))
		require.NoError(t, AssertContainsOnSameLine(out, "ScheduleToStartTimeout", "1m0s"))
		require.NoError(t, AssertContainsOnSameLine(out, "HeartbeatTimeout", "15s"))
		require.NoError(t, AssertContainsOnSameLine(out, "ExecutionTime"))
		require.NoError(t, AssertContainsOnSameLine(out,
			"SearchAttributes", "CustomKeywordField", `data:"\"describe\""`))
		require.NoError(t, AssertContainsOnSameLine(out, "Attempt", "1"))
		require.Contains(t, out, "LastWorkerIdentity")
		require.NotContains(t, out, `{"name":`)
		assertDescribeRequest(t, false)
	})

	s.T().Run("json", func(t *testing.T) {
		res := s.Execute(
			"activity", "describe",
			"-o", "json",
			"--activity-id", "describe-test",
			"--run-id", runID,
			"--address", s.Address(),
		)
		require.NoError(t, res.Err)
		var jsonOut map[string]any
		require.NoError(t, json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
		require.NotEmpty(t, jsonOut["longPollToken"])
		info, ok := jsonOut["info"].(map[string]any)
		require.True(t, ok, "info should be present in JSON describe")
		require.Equal(t, "describe-test", info["activityId"])
		require.NotNil(t, info["activityType"])
		require.NotNil(t, info["taskQueue"])
		priority, ok := info["priority"].(map[string]any)
		require.True(t, ok, "priority should be present in JSON describe")
		require.Equal(t, float64(2), priority["priorityKey"])
		require.Equal(t, "tenant-a", priority["fairnessKey"])
		require.Equal(t, float64(4.5), priority["fairnessWeight"])
		require.Equal(t, "300s", info["scheduleToCloseTimeout"])
		require.Equal(t, "60s", info["scheduleToStartTimeout"])
		require.Equal(t, "30s", info["startToCloseTimeout"])
		require.Equal(t, "15s", info["heartbeatTimeout"])
		retryPolicy, ok := info["retryPolicy"].(map[string]any)
		require.True(t, ok, "retryPolicy should be present in JSON describe")
		require.Equal(t, float64(5), retryPolicy["maximumAttempts"])
		require.Equal(t, "2s", retryPolicy["initialInterval"])
		require.Equal(t, float64(3), retryPolicy["backoffCoefficient"])
		require.Equal(t, "120s", retryPolicy["maximumInterval"])
		assertDescribeRequest(t, true)
	})

	s.T().Run("jsonl", func(t *testing.T) {
		res := s.Execute(
			"activity", "describe",
			"-o", "jsonl",
			"--activity-id", "describe-test",
			"--run-id", runID,
			"--address", s.Address(),
		)
		require.NoError(t, res.Err)
		var jsonlOut map[string]any
		require.NoError(t, json.Unmarshal(res.Stdout.Bytes(), &jsonlOut))
		require.Equal(t, runID, jsonlOut["runId"])
		assertDescribeRequest(t, true)
	})

	s.T().Run("raw", func(t *testing.T) {
		res := s.Execute(
			"activity", "describe",
			"--raw",
			"--activity-id", "describe-test",
			"--run-id", runID,
			"--address", s.Address(),
		)
		require.NoError(t, res.Err)
		rawOut := res.Stdout.String()
		require.Contains(t, rawOut, "describe-test")
		require.Contains(t, rawOut, `{"name":"DevActivity"}`)
		assertDescribeRequest(t, false)
	})
}

func (s *SharedServerSuite) TestActivity_DescribePrincipals() {
	principal := func(name string) *common.ResolvedPrincipal {
		return &common.ResolvedPrincipal{Type: "jwt", NameAtWriteTime: name}
	}
	for _, withPrincipals := range []bool{true, false} {
		name := "missing"
		info := &activitypb.ActivityExecutionInfo{ActivityId: "principal-test"}
		if withPrincipals {
			name = "present"
			info.StartedByPrincipal = principal("starter")
			info.ClosedByPrincipal = principal("closer")
			info.LastWorkerPrincipal = principal("worker")
		}
		s.T().Run(name, func(t *testing.T) {
			h := NewCommandHarness(t)
			h.Options.AdditionalClientGRPCDialOptions = append(h.Options.AdditionalClientGRPCDialOptions,
				grpc.WithChainUnaryInterceptor(func(ctx context.Context, method string, req, reply any,
					cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
					if _, ok := req.(*workflowservice.DescribeActivityExecutionRequest); ok {
						proto.Merge(reply.(proto.Message), &workflowservice.DescribeActivityExecutionResponse{Info: info})
						return nil
					}
					return invoker(ctx, method, req, reply, cc, opts...)
				}))
			for _, format := range []struct {
				name string
				args []string
			}{
				{name: "text"},
				{name: "json", args: []string{"-o", "json"}},
				{name: "jsonl", args: []string{"-o", "jsonl"}},
				{name: "raw", args: []string{"--raw"}},
			} {
				t.Run(format.name, func(t *testing.T) {
					args := append([]string{"activity", "describe", "--activity-id", "principal-test", "--address", s.Address()}, format.args...)
					res := h.Execute(args...)
					require.NoError(t, res.Err)
					out := res.Stdout.String()
					if format.name == "json" || format.name == "jsonl" {
						var result workflowservice.DescribeActivityExecutionResponse
						require.NoError(t, protojson.Unmarshal(res.Stdout.Bytes(), &result))
						require.True(t, proto.Equal(info, result.GetInfo()))
					} else if format.name == "raw" {
						start := strings.Index(out, "{")
						require.NotEqual(t, -1, start)
						var result activitypb.ActivityExecutionInfo
						require.NoError(t, protojson.Unmarshal([]byte(strings.TrimSpace(out[start:])), &result))
						require.True(t, proto.Equal(info, &result))
					} else if withPrincipals && format.name == "text" {
						require.NoError(t, AssertContainsOnSameLine(out, "StartedByPrincipal", "jwt", "starter"))
						require.NoError(t, AssertContainsOnSameLine(out, "ClosedByPrincipal", "jwt", "closer"))
						require.NoError(t, AssertContainsOnSameLine(out, "LastWorkerPrincipal", "jwt", "worker"))
					} else {
						require.NotContains(t, out, "StartedByPrincipal")
						require.NotContains(t, out, "ClosedByPrincipal")
						require.NotContains(t, out, "LastWorkerPrincipal")
					}
				})
			}
		})
	}
}

func (s *SharedServerSuite) TestActivity_Describe_StartDelay() {
	started := s.startActivity("describe-start-delay-test", "--start-delay", "2s")
	runID := started["runId"].(string)

	// Text
	res := s.Execute(
		"activity", "describe",
		"--activity-id", "describe-start-delay-test",
		"--run-id", runID,
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "ActivityId", "describe-start-delay-test")
	s.ContainsOnSameLine(out, "StartDelay", "2s")

	// JSON
	res = s.Execute(
		"activity", "describe",
		"-o", "json",
		"--activity-id", "describe-start-delay-test",
		"--run-id", runID,
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	info, ok := jsonOut["info"].(map[string]any)
	s.True(ok, "info should be present in JSON describe")
	s.Equal("2s", info["startDelay"])

	// Raw
	res = s.Execute(
		"activity", "describe",
		"--raw",
		"--activity-id", "describe-start-delay-test",
		"--run-id", runID,
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	rawOut := res.Stdout.String()
	s.ContainsOnSameLine(rawOut, "startDelay", `"2s"`)
}

func (s *SharedServerSuite) TestActivity_Describe_StructuredOutputIncludesPayloads() {
	s.Worker().OnDevActivity(func(ctx context.Context, input any) (any, error) {
		activity.RecordHeartbeat(ctx, "describe-heartbeat")
		return "describe-result:" + input.(string), nil
	})

	started := s.startActivity("describe-payloads-test", "--input", `"describe-input"`)
	handle := s.Client.GetActivityHandle(client.GetActivityHandleOptions{
		ActivityID: "describe-payloads-test",
		RunID:      started["runId"].(string),
	})
	var result string
	s.NoError(handle.Get(s.Context, &result))
	s.Equal("describe-result:describe-input", result)

	for _, output := range []string{"json", "jsonl"} {
		s.T().Run(output, func(t *testing.T) {
			res := s.Execute(
				"activity", "describe",
				"--output", output,
				"--activity-id", "describe-payloads-test",
				"--run-id", started["runId"].(string),
				"--address", s.Address(),
			)
			require.NoError(t, res.Err)

			var describe map[string]any
			require.NoError(t, json.Unmarshal(res.Stdout.Bytes(), &describe))
			require.Equal(t, []any{"describe-input"}, describe["input"])

			info, ok := describe["info"].(map[string]any)
			require.True(t, ok, "info should be present in structured describe output")
			require.Equal(t, []any{"describe-heartbeat"}, info["heartbeatDetails"])

			outcome, ok := describe["outcome"].(map[string]any)
			require.True(t, ok, "outcome should be present in structured describe output")
			require.Equal(t, []any{"describe-result:describe-input"}, outcome["result"])
		})
	}
}

// Verifies LastFailure is rendered as text, and structured output includes the failure outcome.
func (s *SharedServerSuite) TestActivity_Describe_FailedLastFailure() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return nil, fmt.Errorf("describe-failure-msg")
	})

	started := s.startActivity("describe-fail-test", "--retry-maximum-attempts", "1")

	// Wait for the activity to fail
	handle := s.Client.GetActivityHandle(client.GetActivityHandleOptions{
		ActivityID: "describe-fail-test",
		RunID:      started["runId"].(string),
	})
	_ = handle.Get(s.Context, nil)

	res := s.Execute(
		"activity", "describe",
		"--activity-id", "describe-fail-test",
		"--run-id", started["runId"].(string),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	// LastFailure should be human-readable, not raw JSON
	s.Contains(out, "describe-failure-msg")
	s.NotContains(out, `"message":"describe-failure-msg"`)

	// JSON includes the terminal failure outcome.
	res = s.Execute(
		"activity", "describe",
		"-o", "json",
		"--activity-id", "describe-fail-test",
		"--run-id", started["runId"].(string),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	outcome, ok := jsonOut["outcome"].(map[string]any)
	s.True(ok, "outcome should be present in JSON describe")
	failure, ok := outcome["failure"].(map[string]any)
	s.True(ok, "failure should be present in JSON outcome")
	s.Equal("describe-failure-msg", failure["message"])

	// JSONL includes the same terminal failure outcome.
	res = s.Execute(
		"activity", "describe",
		"-o", "jsonl",
		"--activity-id", "describe-fail-test",
		"--run-id", started["runId"].(string),
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	var jsonlOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonlOut))
	outcome, ok = jsonlOut["outcome"].(map[string]any)
	s.True(ok, "outcome should be present in JSONL describe")
	failure, ok = outcome["failure"].(map[string]any)
	s.True(ok, "failure should be present in JSONL outcome")
	s.Equal("describe-failure-msg", failure["message"])
}

func (s *SharedServerSuite) TestActivity_List() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return "listed", nil
	})

	s.startActivity("list-test-1")
	s.startActivity("list-test-2")
	s.startActivity("list-test-3")

	// Wait for all three to be visible
	s.Eventually(func() bool {
		res := s.Execute(
			"activity", "list",
			"--address", s.Address(),
		)
		out := res.Stdout.String()
		return res.Err == nil &&
			strings.Contains(out, "list-test-1") &&
			strings.Contains(out, "list-test-2") &&
			strings.Contains(out, "list-test-3")
	}, 5*time.Second, 200*time.Millisecond)

	// --limit should cap the number of results
	res := s.Execute(
		"activity", "list",
		"--limit", "2",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	lines := strings.Split(strings.TrimSpace(res.Stdout.String()), "\n")
	s.Equal(3, len(lines), "expected header + 2 rows with --limit 2, got: %s", res.Stdout.String())

	// JSON
	res = s.Execute(
		"activity", "list",
		"-o", "json",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	s.ContainsOnSameLine(out, "activityId", "list-test-1")
	s.ContainsOnSameLine(out, "status", "ACTIVITY_EXECUTION_STATUS_COMPLETED")

	// JSONL
	res = s.Execute(
		"activity", "list",
		"-o", "jsonl",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	jsonlLines := strings.Split(strings.TrimSpace(res.Stdout.String()), "\n")
	s.GreaterOrEqual(len(jsonlLines), 3)
	seen := map[string]bool{}
	for _, line := range jsonlLines {
		var exec struct {
			ActivityId string `json:"activityId"`
		}
		s.NoError(json.Unmarshal([]byte(line), &exec))
		seen[exec.ActivityId] = true
	}
	s.True(seen["list-test-1"])
	s.True(seen["list-test-2"])
	s.True(seen["list-test-3"])
}

func (s *SharedServerSuite) TestActivity_Count() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return "counted", nil
	})

	s.startActivity("count-test")

	// Text
	s.Eventually(func() bool {
		res := s.Execute(
			"activity", "count",
			"--address", s.Address(),
		)
		return res.Err == nil && strings.Contains(res.Stdout.String(), "Total:")
	}, 5*time.Second, 200*time.Millisecond)

	// Grouped text
	s.Eventually(func() bool {
		res := s.Execute(
			"activity", "count",
			"--address", s.Address(),
			"--query", "GROUP BY ExecutionStatus",
		)
		if res.Err != nil {
			return false
		}
		out := res.Stdout.String()
		return strings.Contains(out, "Total:") && strings.Contains(out, "Group total:")
	}, 5*time.Second, 200*time.Millisecond)

	// JSON
	res := s.Execute(
		"activity", "count",
		"--address", s.Address(),
		"-o", "json",
	)
	s.NoError(res.Err)
	var jsonOut map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
	_, ok := jsonOut["count"]
	s.True(ok)
}

// No JSON variant: command produces no output on success in any mode.
func (s *SharedServerSuite) TestActivity_Complete_ByRunId() {
	activityStarted := make(chan struct{})
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		close(activityStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	started := s.startActivity("sa-complete-test")
	runID := started["runId"].(string)
	<-activityStarted

	res := s.Execute(
		"activity", "complete",
		"--activity-id", "sa-complete-test",
		"--run-id", runID,
		"--input", `"completed-externally"`,
		"--identity", identity,
		"--address", s.Address(),
	)
	s.NoError(res.Err)

	handle := s.Client.GetActivityHandle(client.GetActivityHandleOptions{
		ActivityID: "sa-complete-test",
		RunID:      runID,
	})
	var actual string
	s.NoError(handle.Get(s.Context, &actual))
	s.Equal("completed-externally", actual)
}

// No JSON variant: command produces no output on success in any mode.
func (s *SharedServerSuite) TestActivity_Fail_ByRunId() {
	activityStarted := make(chan struct{})
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		close(activityStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	started := s.startActivity("sa-fail-test")
	runID := started["runId"].(string)
	<-activityStarted

	res := s.Execute(
		"activity", "fail",
		"--activity-id", "sa-fail-test",
		"--run-id", runID,
		"--reason", "external-failure",
		"--identity", identity,
		"--address", s.Address(),
	)
	s.NoError(res.Err)

	handle := s.Client.GetActivityHandle(client.GetActivityHandleOptions{
		ActivityID: "sa-fail-test",
		RunID:      runID,
	})
	err := handle.Get(s.Context, nil)
	s.Error(err)
	s.Contains(err.Error(), "external-failure")
}

// No JSON variant: Println outputs the same text regardless of -o json (matches workflow cancel).
func (s *SharedServerSuite) TestActivity_Cancel() {
	activityStarted := make(chan struct{})
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		close(activityStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	started := s.startActivity("cancel-test")
	runID := started["runId"].(string)
	<-activityStarted

	res := s.Execute(
		"activity", "cancel",
		"--activity-id", "cancel-test",
		"--run-id", runID,
		"--reason", "test-cancel",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.Contains(res.Stdout.String(), "Cancellation requested")

	handle := s.Client.GetActivityHandle(client.GetActivityHandleOptions{
		ActivityID: "cancel-test",
		RunID:      runID,
	})
	s.Eventually(func() bool {
		desc, err := handle.Describe(s.Context, client.DescribeActivityOptions{})
		return err == nil && desc.RunState.String() == "CancelRequested"
	}, 5*time.Second, 100*time.Millisecond)
}

// No JSON variant: Println outputs the same text regardless of -o json (matches workflow terminate).
func (s *SharedServerSuite) TestActivity_Terminate() {
	activityStarted := make(chan struct{})
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		close(activityStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	started := s.startActivity("terminate-test")
	runID := started["runId"].(string)
	<-activityStarted

	res := s.Execute(
		"activity", "terminate",
		"--activity-id", "terminate-test",
		"--run-id", runID,
		"--reason", "test-terminate",
		"--address", s.Address(),
	)
	s.NoError(res.Err)
	s.Contains(res.Stdout.String(), "Activity terminated")

	handle := s.Client.GetActivityHandle(client.GetActivityHandleOptions{
		ActivityID: "terminate-test",
		RunID:      runID,
	})
	err := handle.Get(s.Context, nil)
	s.Error(err)
	s.Contains(err.Error(), "terminated")
}

func (s *SharedServerSuite) TestActivity_Delete_Success() {
	activityStarted := make(chan struct{})
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		close(activityStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	started := s.startActivity("delete-test")
	runID := started["runId"].(string)
	<-activityStarted

	res := s.Execute(
		"activity", "delete",
		"--activity-id", "delete-test",
		"--run-id", runID,
		"--address", s.Address(),
		"-y",
	)
	s.NoError(res.Err)
	s.Contains(res.Stdout.String(), "Delete activity succeeded")

	s.Eventually(func() bool {
		handle := s.Client.GetActivityHandle(client.GetActivityHandleOptions{
			ActivityID: "delete-test",
			RunID:      runID,
		})
		err := handle.Get(s.Context, nil)
		return err != nil && strings.Contains(err.Error(), "activity not found")
	}, 5*time.Second, 200*time.Millisecond)
}

func (s *SharedServerSuite) TestActivity_SearchAttributes() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return nil, nil
	})

	for _, sa := range []struct{ name, typ string }{
		{"SATestBool", "Bool"},
		{"SATestInt", "Int"},
		{"SATestDouble", "Double"},
		{"SATestKeyword", "Keyword"},
		{"SATestText", "Text"},
		{"SATestKeywordList", "KeywordList"},
	} {
		res := s.Execute(
			"operator", "search-attribute", "create",
			"--address", s.Address(),
			"--name", sa.name,
			"--type", sa.typ,
		)
		s.NoError(res.Err)
	}

	unique := uuid.NewString()[:8]

	// Bool (JSON bool → NewSearchAttributeKeyBool)
	s.startActivity("sa-bool-"+unique,
		"--search-attribute", `SATestBool=true`,
	)
	s.Eventually(func() bool {
		res := s.Execute("activity", "list", "--address", s.Address(),
			"--query", `SATestBool = true`)
		return res.Err == nil && strings.Contains(res.Stdout.String(), "sa-bool-"+unique)
	}, 5*time.Second, 200*time.Millisecond)

	// Int (JSON number → float64 → sent as Float64; server decodes via schema)
	s.startActivity("sa-int-"+unique,
		"--search-attribute", `SATestInt=42`,
	)
	s.Eventually(func() bool {
		res := s.Execute("activity", "list", "--address", s.Address(),
			"--query", `SATestInt = 42`)
		return res.Err == nil && strings.Contains(res.Stdout.String(), "sa-int-"+unique)
	}, 5*time.Second, 200*time.Millisecond)

	// Double (JSON number → float64 → NewSearchAttributeKeyFloat64)
	s.startActivity("sa-double-"+unique,
		"--search-attribute", `SATestDouble=3.14`,
	)
	s.Eventually(func() bool {
		res := s.Execute("activity", "list", "--address", s.Address(),
			"--query", `SATestDouble = 3.14`)
		return res.Err == nil && strings.Contains(res.Stdout.String(), "sa-double-"+unique)
	}, 5*time.Second, 200*time.Millisecond)

	// Keyword (JSON string → NewSearchAttributeKeyKeyword)
	s.startActivity("sa-keyword-"+unique,
		"--search-attribute", fmt.Sprintf(`SATestKeyword="kw-%s"`, unique),
	)
	s.Eventually(func() bool {
		res := s.Execute("activity", "list", "--address", s.Address(),
			"--query", fmt.Sprintf(`SATestKeyword = "kw-%s"`, unique))
		return res.Err == nil && strings.Contains(res.Stdout.String(), "sa-keyword-"+unique)
	}, 5*time.Second, 200*time.Millisecond)

	// Text (JSON string → sent as Keyword; server decodes via schema)
	s.startActivity("sa-text-"+unique,
		"--search-attribute", fmt.Sprintf(`SATestText="text value %s"`, unique),
	)
	s.Eventually(func() bool {
		res := s.Execute("activity", "list", "--address", s.Address(),
			"--query", fmt.Sprintf(`SATestText = "text value %s"`, unique))
		return res.Err == nil && strings.Contains(res.Stdout.String(), "sa-text-"+unique)
	}, 5*time.Second, 200*time.Millisecond)

	// KeywordList (JSON array → []any → NewSearchAttributeKeyKeywordList)
	s.startActivity("sa-kwlist-"+unique,
		"--search-attribute", `SATestKeywordList=["alpha","beta"]`,
	)
	s.Eventually(func() bool {
		res := s.Execute("activity", "list", "--address", s.Address(),
			"--query", `SATestKeywordList = "alpha"`)
		return res.Err == nil && strings.Contains(res.Stdout.String(), "sa-kwlist-"+unique)
	}, 5*time.Second, 200*time.Millisecond)
}

func (s *SharedServerSuite) TestActivity_SearchAttributes_Datetime() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		return nil, nil
	})

	res := s.Execute(
		"operator", "search-attribute", "create",
		"--address", s.Address(),
		"--name", "SATestDatetime",
		"--type", "Datetime",
	)
	s.NoError(res.Err)

	s.startActivity("sa-datetime-test",
		"--search-attribute", `SATestDatetime="2024-01-15T00:00:00Z"`,
	)
	s.Eventually(func() bool {
		res = s.Execute(
			"activity", "list",
			"--address", s.Address(),
			"--query", `SATestDatetime > "2024-01-14T00:00:00Z"`,
		)
		return res.Err == nil && strings.Contains(res.Stdout.String(), "sa-datetime-test")
	}, 5*time.Second, 200*time.Millisecond)
}

func (s *SharedServerSuite) TestActivity_SearchAttributes_InvalidKeywordList() {
	res := s.Execute(
		"activity", "start",
		"--activity-id", "sa-invalid-kwlist",
		"--type", "DevActivity",
		"--task-queue", s.Worker().Options.TaskQueue,
		"--start-to-close-timeout", "30s",
		"--search-attribute", `Foo=[1,"a"]`,
		"--address", s.Address(),
	)
	s.Error(res.Err)
	s.Contains(res.Err.Error(), "array element 0 is float64, not string")
}

func (s *SharedServerSuite) TestActivity_List_Pagination() {
	runningActivityStarted := make(chan struct{}, 2)
	releaseRunningActivities := make(chan struct{})
	var releaseRunningActivitiesOnce sync.Once
	releaseRunning := func() {
		releaseRunningActivitiesOnce.Do(func() { close(releaseRunningActivities) })
	}
	defer releaseRunning()

	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		if strings.Contains(activity.GetInfo(ctx).ActivityID, "-running-") {
			runningActivityStarted <- struct{}{}
			select {
			case <-releaseRunningActivities:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return "paginated", nil
	})

	uniqueKW := "page-" + uuid.NewString()[:8]
	query := fmt.Sprintf(`CustomKeywordField = "%s"`, uniqueKW)
	completedActivityIDs := []string{
		"page-test-completed-0",
		"page-test-completed-1",
		"page-test-completed-2",
	}
	for _, activityID := range completedActivityIDs {
		started := s.startActivity(activityID,
			"--search-attribute", fmt.Sprintf(`CustomKeywordField="%s"`, uniqueKW),
		)
		handle := s.Client.GetActivityHandle(client.GetActivityHandleOptions{
			ActivityID: activityID,
			RunID:      started["runId"].(string),
		})
		s.NoError(handle.Get(s.Context, nil))
	}

	runningActivityIDs := []string{
		"page-test-running-0",
		"page-test-running-1",
	}
	runningActivityHandles := make([]client.ActivityHandle, 0, len(runningActivityIDs))
	for _, activityID := range runningActivityIDs {
		started := s.startActivity(activityID,
			"--search-attribute", fmt.Sprintf(`CustomKeywordField="%s"`, uniqueKW),
		)
		runningActivityHandles = append(runningActivityHandles, s.Client.GetActivityHandle(client.GetActivityHandleOptions{
			ActivityID: activityID,
			RunID:      started["runId"].(string),
		}))
	}
	runningActivityStartTimeout := time.After(5 * time.Second)
	for range runningActivityIDs {
		select {
		case <-runningActivityStarted:
		case <-runningActivityStartTimeout:
			s.Fail("running activities did not start within timeout")
			return
		}
	}

	// Wait for visibility to contain the stable mix that pagination will traverse.
	visibilityReady := false
	s.Eventually(func() bool {
		res := s.Execute(
			"activity", "list",
			"-o", "json",
			"--address", s.Address(),
			"--query", query,
		)
		if res.Err != nil {
			return false
		}
		var activities []struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(res.Stdout.Bytes(), &activities); err != nil {
			return false
		}
		statusCounts := make(map[string]int)
		for _, activity := range activities {
			statusCounts[activity.Status]++
		}
		visibilityReady = len(activities) == 5 &&
			statusCounts["ACTIVITY_EXECUTION_STATUS_COMPLETED"] == len(completedActivityIDs) &&
			statusCounts["ACTIVITY_EXECUTION_STATUS_RUNNING"] == len(runningActivityIDs)
		return visibilityReady
	}, 10*time.Second, 200*time.Millisecond)
	if !visibilityReady {
		return
	}

	// Small page size forces multi-page fetching across both running and completed activities.
	res := s.Execute(
		"activity", "list",
		"--page-size", "2",
		"--address", s.Address(),
		"--query", query,
	)
	s.NoError(res.Err)
	out := res.Stdout.String()
	for _, activityID := range completedActivityIDs {
		s.ContainsOnSameLine(out, "Completed", activityID)
		s.Equal(1, strings.Count(out, activityID))
	}
	for _, activityID := range runningActivityIDs {
		s.ContainsOnSameLine(out, "Running", activityID)
		s.Equal(1, strings.Count(out, activityID))
	}

	// --limit 3 with page-size 2 should return exactly 3
	res = s.Execute(
		"activity", "list",
		"--page-size", "2",
		"--limit", "3",
		"--address", s.Address(),
		"--query", query,
	)
	s.NoError(res.Err)
	s.Equal(3, strings.Count(res.Stdout.String(), "page-test-"))

	releaseRunning()
	for _, handle := range runningActivityHandles {
		s.NoError(handle.Get(s.Context, nil))
	}
}

func (s *SharedServerSuite) TestActivity_Terminate_DefaultReason_NoUnknownUser() {
	activityStarted := make(chan struct{})
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		close(activityStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	})

	started := s.startActivity("terminate-default-reason-test")
	runID := started["runId"].(string)
	<-activityStarted

	res := s.Execute(
		"activity", "terminate",
		"--activity-id", "terminate-default-reason-test",
		"--run-id", runID,
		"--address", s.Address(),
	)
	s.NoError(res.Err)

	res = s.Execute(
		"activity", "result", "-o", "json",
		"--activity-id", "terminate-default-reason-test",
		"--run-id", runID,
		"--address", s.Address(),
	)
	s.Error(res.Err)
	var outcome map[string]any
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &outcome))
	failureMsg, _ := outcome["failure"].(map[string]any)["message"].(string)
	s.Contains(failureMsg, "Requested from CLI by")
	s.NotContains(failureMsg, "<unknown-user>")
}

// batch operators (cancel, terminate, delete) on standalone activities
func (s *SharedServerSuite) TestActivity_CancelTerminateDelete_BatchSuccess() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		// don't complete the activity
		return nil, activity.ErrResultPending
	})

	for _, operator := range []string{"cancel", "terminate", "delete"} {
		uniqueKW := operator + "-" + uuid.NewString()[:8]
		activityIds := make([]string, 0, 5)
		for i := 0; i < 5; i++ {
			activityId := fmt.Sprintf("%s-test-%d", operator, i)
			activityIds = append(activityIds, activityId)
			s.startActivity(activityId,
				"--search-attribute", fmt.Sprintf(`CustomKeywordField="%s"`, uniqueKW),
			)
		}

		// Wait for all to be visible
		s.Eventually(func() bool {
			res := s.Execute(
				"activity", "list",
				"--address", s.Address(),
				"--query", fmt.Sprintf(`CustomKeywordField = "%s" AND ExecutionStatus = "Running"`, uniqueKW),
			)
			return res.Err == nil && strings.Count(res.Stdout.String(), operator+"-test-") >= 5
		}, 5*time.Second, 200*time.Millisecond)

		// Send cancel, terminate or delete
		reason := "test batch " + operator
		res := s.Execute(
			"activity", operator,
			"--address", s.Address(),
			"--query", fmt.Sprintf(`CustomKeywordField = "%s"`, uniqueKW),
			"--reason", reason,
			"-y",
		)
		s.NoError(res.Err)
		s.Contains(res.Stdout.String(), "Started batch")

		// get job ID for later check.
		lines := strings.Split(strings.TrimSpace(res.Stdout.String()), "\n")
		s.Equal(2, len(lines), "expected one success line")
		parts := strings.Split(lines[1], ":")
		s.Equal(2, len(parts), "expected success line to contain job ID")
		jobId := strings.TrimSpace(parts[1])

		switch operator {
		case "cancel":
			// Wait for all to be canceled
			s.Eventually(func() bool {
				count := 0
				for _, activityId := range activityIds {
					handle := s.Client.GetActivityHandle(client.GetActivityHandleOptions{
						ActivityID: activityId,
					})
					desc, err := handle.Describe(s.Context, client.DescribeActivityOptions{})
					if err == nil && desc.RunState.String() == "CancelRequested" {
						count++
					}
				}
				return count >= 5
			}, 5*time.Second, 200*time.Millisecond)

		case "terminate":
			// Wait for all to be terminated
			s.Eventually(func() bool {
				res := s.Execute(
					"activity", "list",
					"--address", s.Address(),
					"--query", fmt.Sprintf(`CustomKeywordField = "%s" AND ExecutionStatus = "Terminated"`, uniqueKW),
				)
				return res.Err == nil && strings.Count(res.Stdout.String(), operator+"-test-") >= 5
			}, 5*time.Second, 200*time.Millisecond)

		case "delete":
			// Wait for all to be deleted
			s.Eventually(func() bool {
				res := s.Execute(
					"activity", "list",
					"--address", s.Address(),
					"--query", fmt.Sprintf(`CustomKeywordField = "%s"`, uniqueKW),
				)
				return res.Err == nil && strings.Count(res.Stdout.String(), operator+"-test-") == 0
			}, 5*time.Second, 200*time.Millisecond)
		}

		// check batch job has no failure
		res = s.Execute(
			"batch", "describe",
			"--address", s.Address(),
			"--job-id", jobId,
		)
		s.NoError(res.Err)
		out := res.Stdout.String()
		s.ContainsOnSameLine(out, "CompletedCount", "5/5")
		s.ContainsOnSameLine(out, "FailureCount", "0/5")

		// check for reason
		res = s.Execute(
			"batch", "describe",
			"--address", s.Address(),
			"--job-id", jobId,
			"-o", "json",
		)
		s.NoError(res.Err)
		var jsonOut map[string]any
		s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
		s.Equal(reason, jsonOut["reason"])
	}
}

func (s *SharedServerSuite) TestActivity_CancelTerminateDelete_BatchFailed() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		// don't complete the activity
		return nil, activity.ErrResultPending
	})

	for _, operator := range []string{"cancel", "terminate", "delete"} {
		uniqueKW := operator + "-test-fail-" + uuid.NewString()[:8]
		activityId := operator + "-test-fail"
		runId := operator + "-test-run-id"

		query := fmt.Sprintf(`CustomKeywordField = "%s"`, uniqueKW)
		res := s.Execute(
			"activity", operator,
			"--address", s.Address(),
			"--activity-id", activityId,
			"--query", query,
			"-y",
		)
		s.Error(res.Err)
		s.Contains(res.Err.Error(), "cannot set query when activity ID is set")

		res = s.Execute(
			"activity", operator,
			"--address", s.Address(),
			"--run-id", runId,
		)
		s.Error(res.Err)
		s.Contains(res.Err.Error(), "must set either activity ID or query")

		res = s.Execute(
			"activity", operator,
			"--address", s.Address(),
			"--activity-id", activityId,
			"--run-id", runId,
			"--query", query,
			"-y",
		)
		s.Error(res.Err)
		s.Contains(res.Err.Error(), "cannot set query when activity ID is set")

		res = s.Execute(
			"activity", operator,
			"--address", s.Address(),
			"--activity-id", activityId,
			"--rps", "10",
		)
		s.Error(res.Err)
		s.Contains(res.Err.Error(), "cannot set rps when activity ID is set")

		res = s.Execute(
			"activity", operator,
			"--address", s.Address(),
			"--run-id", runId,
			"--query", query,
			"-y",
		)
		s.Error(res.Err)
		s.Contains(res.Err.Error(), "cannot set run ID when query is set")

		if operator != "delete" {
			res = s.Execute(
				"activity", operator,
				"--address", s.Address(),
				"--activity-id", activityId,
				"-y",
			)
			s.Error(res.Err)
			s.Contains(res.Err.Error(), "cannot set 'yes' when activity ID is set")
		}
	}
}

func (s *SharedServerSuite) TestActivity_CancelTerminateDelete_BatchDefaultReason() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		// don't complete the activity
		return nil, activity.ErrResultPending
	})

	for _, operator := range []string{"cancel", "terminate", "delete"} {
		// Send cancel, terminate or delete with default reason
		res := s.Execute(
			"activity", operator,
			"--address", s.Address(),
			"--query", `CustomKeywordField = "UnknownValue"`,
			"-y",
		)
		s.NoError(res.Err)
		s.Contains(res.Stdout.String(), "Started batch")

		// get job ID for later check.
		lines := strings.Split(strings.TrimSpace(res.Stdout.String()), "\n")
		s.Equal(2, len(lines), "expected two lines, confirmation and success message")
		parts := strings.Split(lines[1], ":")
		s.Equal(2, len(parts), "expected success line to contain job ID")
		jobId := strings.TrimSpace(parts[1])

		// check for reason
		res = s.Execute(
			"batch", "describe",
			"--address", s.Address(),
			"--job-id", jobId,
			"-o", "json",
		)
		s.NoError(res.Err)
		var jsonOut map[string]any
		s.NoError(json.Unmarshal(res.Stdout.Bytes(), &jsonOut))
		s.Contains(jsonOut["reason"], "Requested from CLI by")
	}
}

func (s *SharedServerSuite) TestActivity_CancelTerminateDelete_BatchRateLimit() {
	s.Worker().OnDevActivity(func(ctx context.Context, a any) (any, error) {
		// don't complete the activity
		return nil, activity.ErrResultPending
	})

	// following borrowed from testTerminateBatchWorkflow to intercept batch request
	var lastRequestLock sync.Mutex
	var startBatchRequest *workflowservice.StartBatchOperationRequest
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			lastRequestLock.Lock()
			if r, ok := req.(*workflowservice.StartBatchOperationRequest); ok {
				startBatchRequest = r
			}
			lastRequestLock.Unlock()
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	for _, operator := range []string{"cancel", "terminate", "delete"} {
		uniqueKW := operator + "-rps-" + uuid.NewString()[:8]
		iterations := 2
		activityIds := make([]string, 0, iterations)
		for i := 0; i < iterations; i++ {
			activityId := fmt.Sprintf("%s-test-rps-%d", operator, i)
			activityIds = append(activityIds, activityId)
			s.startActivity(activityId,
				"--search-attribute", fmt.Sprintf(`CustomKeywordField="%s"`, uniqueKW),
			)
		}

		// Wait for all to be visible
		s.Eventually(func() bool {
			res := s.Execute(
				"activity", "list",
				"--address", s.Address(),
				"--query", fmt.Sprintf(`CustomKeywordField = "%s" AND ExecutionStatus = "Running"`, uniqueKW),
			)
			return res.Err == nil && strings.Count(res.Stdout.String(), operator+"-test-") >= iterations
		}, 5*time.Second, 200*time.Millisecond)

		// Send cancel, terminate or delete
		var rps float32 = 1
		s.CommandHarness.Stdin.WriteString("y\n")
		res := s.Execute(
			"activity", operator,
			"--address", s.Address(),
			"--query", fmt.Sprintf(`CustomKeywordField = "%s"`, uniqueKW),
			"--rps", fmt.Sprint(rps),
		)
		s.NoError(res.Err)
		s.Contains(res.Stdout.String(), "Started batch")

		s.NotNil(startBatchRequest)
		s.Equal(rps, startBatchRequest.MaxOperationsPerSecond)
	}
}
