package temporalcli_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	deploymentpb "go.temporal.io/api/deployment/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workerpb "go.temporal.io/api/worker/v1"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type heartbeatJSON struct {
	Heartbeat workerHeartbeat `json:"workerHeartbeat"`
}

type workerHeartbeat struct {
	WorkerInstanceKey         string            `json:"workerInstanceKey"`
	WorkerIdentity            string            `json:"workerIdentity"`
	HostInfo                  hostInfo          `json:"hostInfo"`
	TaskQueue                 string            `json:"taskQueue"`
	DeploymentVersion         deploymentVersion `json:"deploymentVersion"`
	SdkName                   string            `json:"sdkName"`
	SdkVersion                string            `json:"sdkVersion"`
	Status                    string            `json:"status"`
	StartTime                 time.Time         `json:"startTime"`
	HeartbeatTime             time.Time         `json:"heartbeatTime"`
	ElapsedSinceLastHeartbeat string            `json:"elapsedSinceLastHeartbeat"`
}
type hostInfo struct {
	HostName string `json:"hostName"`
}

type deploymentVersion struct {
	DeploymentName string `json:"deploymentName"`
	BuildId        string `json:"buildId"`
}

func (s *SharedServerSuite) TestWorkerHeartbeat_List() {
	heartbeat, err := s.recordWorkerHeartbeat()
	s.NoError(err)

	sentHeartbeatJSON := s.waitForWorkerListJSON(heartbeat.TaskQueue, heartbeat.WorkerInstanceKey)

	s.Equal(heartbeat.WorkerIdentity, sentHeartbeatJSON.Heartbeat.WorkerIdentity)
	s.Equal(heartbeat.TaskQueue, sentHeartbeatJSON.Heartbeat.TaskQueue)
	s.Equal(heartbeat.WorkerInstanceKey, sentHeartbeatJSON.Heartbeat.WorkerInstanceKey)
	s.Equal(heartbeat.StartTime.AsTime(), sentHeartbeatJSON.Heartbeat.StartTime)

	res := s.Execute(
		"worker", "list",
		"--address", s.Address(),
		"--query", fmt.Sprintf("TaskQueue=\"%s\"", heartbeat.TaskQueue),
	)
	s.NoError(res.Err)
	s.ContainsOnSameLine(res.Stdout.String(), heartbeat.WorkerInstanceKey, heartbeat.TaskQueue, heartbeat.WorkerIdentity)
}

func (s *SharedServerSuite) TestWorkerCount() {
	heartbeat, err := s.recordWorkerHeartbeat()
	s.NoError(err)

	// Wait for worker to be visible
	s.waitForWorkerListJSON(heartbeat.TaskQueue, heartbeat.WorkerInstanceKey)

	// Count with query filter
	res := s.Execute(
		"worker", "count",
		"--address", s.Address(),
		"--query", fmt.Sprintf("TaskQueue=\"%s\"", heartbeat.TaskQueue),
	)
	s.NoError(res.Err)
	s.Contains(res.Stdout.String(), "1")

	// JSON output
	res = s.Execute(
		"worker", "count",
		"--address", s.Address(),
		"--query", fmt.Sprintf("TaskQueue=\"%s\"", heartbeat.TaskQueue),
		"--output", "json",
	)
	s.NoError(res.Err)

	var parsed struct {
		Count json.Number `json:"count"`
	}
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &parsed))
	s.Equal("1", parsed.Count.String())
}

func (s *SharedServerSuite) TestWorkerHeartbeat_List_IncludeSystemWorkers() {
	var lastRequestLock sync.Mutex
	var listWorkersRequest *workflowservice.ListWorkersRequest
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			if r, ok := req.(*workflowservice.ListWorkersRequest); ok {
				lastRequestLock.Lock()
				listWorkersRequest = r
				lastRequestLock.Unlock()
				return nil
			}
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	res := s.Execute(
		"worker", "list",
		"--address", s.Address(),
		"--include-system-workers",
	)
	s.NoError(res.Err)

	lastRequestLock.Lock()
	req := listWorkersRequest
	lastRequestLock.Unlock()
	s.NotNil(req)
	s.True(req.GetIncludeSystemWorkers())
}

// Worker list can display summary-only responses and still supports older servers.
func (s *SharedServerSuite) TestWorkerListResponseCompatibility() {
	legacy := &workerpb.WorkerInfo{
		WorkerHeartbeat: &workerpb.WorkerHeartbeat{
			WorkerInstanceKey: "legacy-key",
			WorkerIdentity:    "legacy-identity",
			TaskQueue:         "test-queue",
			HeartbeatTime:     timestamppb.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		},
	}
	summary := &workerpb.WorkerListInfo{
		WorkerInstanceKey: "summary-key",
		WorkerIdentity:    "summary-identity",
		TaskQueue:         "test-queue",
		HostName:          "summary-host",
	}
	s.CommandHarness.Options.AdditionalClientGRPCDialOptions = append(
		s.CommandHarness.Options.AdditionalClientGRPCDialOptions,
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string, req, reply any,
			cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			if request, ok := req.(*workflowservice.ListWorkersRequest); ok {
				response := reply.(*workflowservice.ListWorkersResponse)
				switch request.GetQuery() {
				case "summary-only":
					response.Workers = []*workerpb.WorkerListInfo{summary}
				case "mixed":
					response.Workers = []*workerpb.WorkerListInfo{summary}
					response.WorkersInfo = []*workerpb.WorkerInfo{
						legacy,
						{WorkerHeartbeat: &workerpb.WorkerHeartbeat{
							WorkerInstanceKey: summary.GetWorkerInstanceKey(),
							WorkerIdentity:    legacy.GetWorkerHeartbeat().GetWorkerIdentity(),
							HeartbeatTime:     legacy.GetWorkerHeartbeat().GetHeartbeatTime(),
						}},
					}
				default:
					response.WorkersInfo = []*workerpb.WorkerInfo{legacy}
				}
				return nil
			}
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)

	for _, query := range []string{"summary-only", "mixed"} {
		s.T().Run(query, func(t *testing.T) {
			args := []string{"worker", "list", "--address", s.Address(), "--query", query}
			res := s.Execute(args...)
			require.NoError(t, res.Err)
			require.Regexp(t, `(?m)summary-key[^\n]*test-queue[^\n]*summary-identity[^\n]*summary-host`, res.Stdout.String())
			require.NotContains(t, res.Stdout.String(), "legacy-key")

			res = s.Execute(append(args, "--output", "json")...)
			require.NoError(t, res.Err)
			var rows []heartbeatJSON
			require.NoError(t, json.Unmarshal(res.Stdout.Bytes(), &rows))
			require.Len(t, rows, 1)
			require.Equal(t, "summary-key", rows[0].Heartbeat.WorkerInstanceKey)
			require.Equal(t, "summary-host", rows[0].Heartbeat.HostInfo.HostName)
			require.True(t, rows[0].Heartbeat.HeartbeatTime.IsZero())
		})
	}

	s.T().Run("legacy-only", func(t *testing.T) {
		res := s.Execute("worker", "list", "--address", s.Address(), "--output", "json")
		require.NoError(t, res.Err)
		var rows []heartbeatJSON
		require.NoError(t, json.Unmarshal(res.Stdout.Bytes(), &rows))
		require.Len(t, rows, 1)
		require.Equal(t, "legacy-key", rows[0].Heartbeat.WorkerInstanceKey)
		require.Equal(t, legacy.GetWorkerHeartbeat().GetHeartbeatTime().AsTime(), rows[0].Heartbeat.HeartbeatTime)
	})
}

func (s *SharedServerSuite) TestWorkerHeartbeat_Describe() {
	heartbeat, err := s.recordWorkerHeartbeat()
	s.NoError(err)

	res := s.Execute(
		"worker", "describe",
		"--address", s.Address(),
		"--worker-instance-key", heartbeat.WorkerInstanceKey,
		"--output", "json",
	)
	s.NoError(res.Err)

	var parsed heartbeatJSON
	s.NoError(json.Unmarshal(res.Stdout.Bytes(), &parsed))

	s.Equal(heartbeat.WorkerInstanceKey, parsed.Heartbeat.WorkerInstanceKey)
	s.Equal(heartbeat.TaskQueue, parsed.Heartbeat.TaskQueue)
	s.Equal(heartbeat.WorkerIdentity, parsed.Heartbeat.WorkerIdentity)
	s.False(parsed.Heartbeat.StartTime.IsZero())
	s.False(parsed.Heartbeat.HeartbeatTime.IsZero())

	res = s.Execute(
		"worker", "describe",
		"--address", s.Address(),
		"--worker-instance-key", heartbeat.WorkerInstanceKey,
	)
	s.NoError(res.Err)
	s.Contains(res.Stdout.String(), heartbeat.WorkerIdentity)
}

// Worker drain shuts down only a Worker that the server does not list, and only once confirmed.
func (s *SharedServerSuite) TestWorkerDrain() {
	alive, err := s.recordWorkerHeartbeat()
	s.NoError(err)
	deadKey := "dead-worker-" + uuid.NewString()

	for _, tc := range []struct {
		name        string
		key         string
		namespace   string
		stdin       string
		args        []string
		describeErr error
		drained     bool
		output      string
		errors      []string
	}{
		{name: "confirmed", key: deadKey, stdin: "y\n", drained: true, output: "Drain Worker \"" + deadKey + "\"? y/N Drain requested"},
		{name: "yes flag", key: deadKey, args: []string{"--yes"}, drained: true, output: "Drain requested"},
		{name: "json with yes flag", key: deadKey, args: []string{"--yes", "--output", "json"}, drained: true},
		{name: "no worker listed in namespace", key: deadKey, args: []string{"--yes"}, drained: true, output: "Drain requested",
			describeErr: serviceerror.NewNamespaceNotFound(uuid.NewString())},
		{name: "empty key", args: []string{"--yes"}, errors: []string{"must not be empty"}},
		{name: "json without yes flag", key: deadKey, args: []string{"--output", "json"}, errors: []string{"must bypass prompts"}},
		{name: "denied", key: deadKey, stdin: "n\n", errors: []string{"user denied confirmation"}},
		{name: "alive", key: alive.GetWorkerInstanceKey(), args: []string{"--yes"},
			errors: []string{"still lists it as alive", alive.GetHeartbeatTime().AsTime().Format(time.RFC3339), alive.GetTaskQueue()}},
		{name: "liveness unknown", key: deadKey, args: []string{"--yes"}, describeErr: serviceerror.NewPermissionDenied("no access", ""),
			errors: []string{"unable to check whether worker is still alive", "no access"}},
		{name: "unknown namespace", key: deadKey, namespace: "missing-" + uuid.NewString(), args: []string{"--yes"},
			errors: []string{"unable to drain worker", "is not found"}},
	} {
		s.T().Run(tc.name, func(t *testing.T) {
			h := NewCommandHarness(t)
			defer h.Close()
			var shutdown *workflowservice.ShutdownWorkerRequest
			h.Options.AdditionalClientGRPCDialOptions = append(
				h.Options.AdditionalClientGRPCDialOptions,
				grpc.WithChainUnaryInterceptor(func(
					ctx context.Context,
					method string, req, reply any,
					cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
				) error {
					switch r := req.(type) {
					case *workflowservice.DescribeWorkerRequest:
						if tc.describeErr != nil {
							return serviceerror.ToStatus(tc.describeErr).Err() // as the server sends it
						}
					case *workflowservice.ShutdownWorkerRequest:
						if tc.namespace != "" {
							break // the server rejects the unknown namespace
						}
						shutdown = r
						return nil
					}
					return invoker(ctx, method, req, reply, cc, opts...)
				}),
			)
			h.Stdin.WriteString(tc.stdin)

			args := []string{"worker", "drain", "--address", s.Address(), "--worker-instance-key", tc.key}
			if tc.namespace != "" {
				args = append(args, "--namespace", tc.namespace)
			}
			res := h.Execute(append(args, tc.args...)...)

			require.Contains(t, res.Stdout.String(), tc.output)
			if !tc.drained {
				require.Nil(t, shutdown)
				for _, message := range tc.errors {
					require.ErrorContains(t, res.Err, message)
				}
				return
			}
			require.NoError(t, res.Err)
			require.Contains(t, res.Stderr.String(), "a\nmistyped key looks the same")
			require.NotContains(t, res.Stdout.String(), "mistyped key")
			if slices.Contains(tc.args, "json") {
				require.JSONEq(t, fmt.Sprintf(`{"workerInstanceKey": %q, "status": "DRAIN_REQUESTED"}`, tc.key), res.Stdout.String())
			}
			require.NotNil(t, shutdown)
			require.Equal(t, s.Namespace(), shutdown.GetNamespace())
			require.Equal(t, tc.key, shutdown.GetWorkerInstanceKey())
			require.Equal(t, tc.key, shutdown.GetStickyTaskQueue())
			// The server drains only if the final heartbeat is from a multi-session Worker.
			require.Equal(t, tc.key, shutdown.GetWorkerHeartbeat().GetWorkerInstanceKey())
			require.Equal(t, enumspb.WORKER_STATUS_SHUTDOWN, shutdown.GetWorkerHeartbeat().GetStatus())
			require.NotNil(t, shutdown.GetWorkerHeartbeat().GetSessionOptions().GetMultiSession())
		})
	}
}

func (s *SharedServerSuite) recordWorkerHeartbeat() (*workerpb.WorkerHeartbeat, error) {
	workerIdentity := "heartbeat-list-" + uuid.NewString()
	taskQueue := "heartbeat-tq-" + uuid.NewString()
	instanceKey := "heartbeat-instance-" + uuid.NewString()
	hostName := "heartbeat-host-" + uuid.NewString()
	deploymentName := "heartbeat-deployment-" + uuid.NewString()
	buildID := "heartbeat-build-" + uuid.NewString()
	status := enumspb.WORKER_STATUS_RUNNING
	startTime := time.Now().UTC().Add(-1 * time.Minute).Truncate(time.Second)
	heartbeatTime := time.Now().UTC().Truncate(time.Second)

	hb := &workerpb.WorkerHeartbeat{
		WorkerInstanceKey: instanceKey,
		WorkerIdentity:    workerIdentity,
		TaskQueue:         taskQueue,
		DeploymentVersion: &deploymentpb.WorkerDeploymentVersion{
			DeploymentName: deploymentName,
			BuildId:        buildID,
		},
		HostInfo: &workerpb.WorkerHostInfo{
			HostName: hostName,
		},
		SdkName:                   "temporal-go-sdk",
		SdkVersion:                "v0.0.0-test",
		Status:                    status,
		StartTime:                 timestamppb.New(startTime),
		HeartbeatTime:             timestamppb.New(heartbeatTime),
		ElapsedSinceLastHeartbeat: durationpb.New(5 * time.Second),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := s.Client.WorkflowService().RecordWorkerHeartbeat(ctx, &workflowservice.RecordWorkerHeartbeatRequest{
		Namespace:       s.Namespace(),
		Identity:        identity,
		WorkerHeartbeat: []*workerpb.WorkerHeartbeat{hb},
	})
	s.NoError(err)

	return hb, nil
}

func (s *SharedServerSuite) waitForWorkerListJSON(taskQueue, instanceKey string) heartbeatJSON {
	var row heartbeatJSON

	s.EventuallyWithT(func(t *assert.CollectT) {
		res := s.Execute(
			"worker", "list",
			"--address", s.Address(),
			"--query", fmt.Sprintf("TaskQueue=\"%s\"", taskQueue),
			"--output", "json",
		)
		assert.NoError(t, res.Err)

		var parsed []heartbeatJSON
		if !assert.NoError(t, json.Unmarshal(res.Stdout.Bytes(), &parsed)) {
			return
		}
		if len(parsed) == 0 {
			assert.Fail(t, "no workers returned yet")
			return
		}

		for _, candidate := range parsed {
			if candidate.Heartbeat.WorkerInstanceKey == instanceKey {
				row = candidate
				return
			}
		}

		assert.Failf(t, "worker instance key not yet found", "%s", instanceKey)
	}, 5*time.Second, 200*time.Millisecond)

	s.NotEmpty(row.Heartbeat.WorkerInstanceKey)
	return row
}
