package cliext_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/temporalio/cli/cliext"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
)

type mockOAuthServer struct {
	t        *testing.T
	server   *httptest.Server
	tokenURL string

	TokenRefreshHandler func(http.ResponseWriter, *http.Request)
}

func newMockOAuthServer(t *testing.T) *mockOAuthServer {
	m := &mockOAuthServer{t: t}

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("grant_type") == "refresh_token" {
			if m.TokenRefreshHandler == nil {
				http.Error(w, "TokenRefreshHandler not set", http.StatusInternalServerError)
				return
			}
			m.TokenRefreshHandler(w, r)
		}
	})

	m.server = httptest.NewServer(mux)
	m.tokenURL = m.server.URL + "/token"
	t.Cleanup(m.server.Close)

	return m
}

func TestClientOptionsBuilder_OptionsPassedThrough(t *testing.T) {
	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{
			DisableConfigFile:    true,
			ClientConnectTimeout: cliext.FlagDuration(5 * time.Second),
		},
		ClientOptions: cliext.ClientOptions{
			Address:         "my-custom-host:7233",
			Namespace:       "my-namespace",
			ApiKey:          "my-api-key",
			Identity:        "my-identity",
			ClientAuthority: "my-authority",
			CodecEndpoint:   "http://localhost:8080/codec",
			CodecAuth:       "my-codec-auth",
			GrpcMeta:        []string{"key1=value1", "key2=value2"},
		},
	}
	opts, err := builder.Build(t.Context())

	require.NoError(t, err)
	assert.Equal(t, "my-custom-host:7233", opts.HostPort)
	assert.Equal(t, "my-namespace", opts.Namespace)
	assert.NotNil(t, opts.Credentials)
	assert.Equal(t, "my-identity", opts.Identity)
	assert.Equal(t, "my-authority", opts.ConnectionOptions.Authority)
	assert.Equal(t, 5*time.Second, opts.ConnectionOptions.GetSystemInfoTimeout)
	// CodecEndpoint/CodecAuth result in a gRPC interceptor being added
	assert.NotEmpty(t, opts.ConnectionOptions.DialOptions)
	// GrpcMeta results in a HeadersProvider being set
	assert.NotNil(t, opts.HeadersProvider)
}

func TestClientOptionsBuilder_NamespaceReplacementInAddress(t *testing.T) {
	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{
			DisableConfigFile: true,
		},
		ClientOptions: cliext.ClientOptions{
			Address:   "${namespace}.api.temporal.io:7233",
			Namespace: "my-namespace",
		},
	}

	opts, err := builder.Build(t.Context())

	require.NoError(t, err)
	assert.Equal(t, "my-namespace.api.temporal.io:7233", opts.HostPort)
}

func TestClientOptionsBuilder_OAuth_ValidToken(t *testing.T) {
	s := newMockOAuthServer(t)
	configFile := createTestOAuthConfig(t, s.tokenURL, time.Now().Add(time.Hour))

	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{
			ConfigFile: configFile,
		},
		ClientOptions: cliext.ClientOptions{
			Address:   "localhost:17233",
			Namespace: "my-namespace",
		},
	}
	opts, err := builder.Build(t.Context())

	require.NoError(t, err)
	assert.NotNil(t, opts.Credentials)
}

func TestClientOptionsBuilder_OAuth_Refresh(t *testing.T) {
	s := newMockOAuthServer(t)
	s.TokenRefreshHandler = func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"access_token":"refreshed-token","refresh_token":"new-refresh-token","expires_in":3600,"token_type":"Bearer"}`)
	}

	configFile := createTestOAuthConfig(t, s.tokenURL, time.Now().Add(-time.Hour))

	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{
			ConfigFile: configFile,
		},
		ClientOptions: cliext.ClientOptions{
			Address:   "localhost:17233",
			Namespace: "my-namespace",
		},
	}
	opts, err := builder.Build(context.Background())

	require.NoError(t, err)
	assert.NotNil(t, opts.Credentials)

	// Create a client and attempt to dial to force the token refresh.
	// This will fail to connect since there's no server, but it will trigger
	// the OAuth token refresh and persistence.
	_, _ = client.Dial(opts)

	// Verify that the refreshed token was persisted to the config file
	result, err := cliext.LoadClientOAuth(cliext.LoadClientOAuthOptions{
		ConfigFilePath: configFile,
	})
	require.NoError(t, err)
	require.NotNil(t, result.OAuth)
	assert.Equal(t, "refreshed-token", result.OAuth.Token.AccessToken)
	assert.Equal(t, "new-refresh-token", result.OAuth.Token.RefreshToken)
}

func TestClientOptionsBuilder_OAuth_NoConfigFile(t *testing.T) {
	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{
			ConfigFile:        "/non/existent/path.toml",
			DisableConfigFile: true,
		},
		ClientOptions: cliext.ClientOptions{
			Address:   "localhost:17233",
			Namespace: "my-namespace",
		},
	}
	opts, err := builder.Build(t.Context())

	require.NoError(t, err)
	assert.Nil(t, opts.Credentials)
}

func TestClientOptionsBuilder_OAuth_NoOAuthConfigured(t *testing.T) {
	configFile := filepath.Join(t.TempDir(), "config.toml")
	err := os.WriteFile(configFile, []byte{}, 0600) // empty
	require.NoError(t, err)

	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{
			ConfigFile: configFile,
		},
		ClientOptions: cliext.ClientOptions{
			Address:   "localhost:17233",
			Namespace: "my-namespace",
		},
	}
	opts, err := builder.Build(t.Context())

	require.NoError(t, err)
	assert.Nil(t, opts.Credentials)
}

func TestClientOptionsBuilder_OAuth_DisableConfigFile(t *testing.T) {
	s := newMockOAuthServer(t)
	configFileWithOAuth := createTestOAuthConfig(t, s.tokenURL, time.Now().Add(time.Hour))

	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{
			ConfigFile:        configFileWithOAuth,
			DisableConfigFile: true, // disables loading config file
		},
		ClientOptions: cliext.ClientOptions{
			Address:   "localhost:17233",
			Namespace: "my-namespace",
		},
	}
	opts, err := builder.Build(t.Context())

	require.NoError(t, err)
	assert.Nil(t, opts.Credentials)
}

func TestClientOptionsBuilder_OAuth_APIKeyTakesPrecedence(t *testing.T) {
	s := newMockOAuthServer(t)
	configFileWithOAuth := createTestOAuthConfig(t, s.tokenURL, time.Now().Add(time.Hour))

	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{
			ConfigFile: configFileWithOAuth,
		},
		ClientOptions: cliext.ClientOptions{
			Address:   "localhost:17233",
			Namespace: "my-namespace",
			ApiKey:    "explicit-api-key", // takes precedence
		},
	}
	opts, err := builder.Build(t.Context())

	require.NoError(t, err)
	assert.NotNil(t, opts.Credentials)
}

func TestClientOptionsBuilder_OAuth_NonDefaultNamespaceRequired(t *testing.T) {
	configFileWithOAuth := createTestOAuthConfig(t, "", time.Now().Add(time.Hour))

	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{
			ConfigFile: configFileWithOAuth,
		},
		ClientOptions: cliext.ClientOptions{
			Address:   "${namespace}.api.temporal.io:7233",
			Namespace: "default",
		},
	}

	_, err := builder.Build(t.Context())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "namespace is required")
}

func createTestOAuthConfig(t *testing.T, tokenURL string, expiry time.Time) string {
	t.Helper()
	configFile := filepath.Join(t.TempDir(), "config.toml")
	err := cliext.StoreClientOAuth(cliext.StoreClientOAuthOptions{
		ConfigFilePath: configFile,
		OAuth: &cliext.OAuthConfig{
			ClientConfig: &oauth2.Config{
				ClientID:     "test-client",
				ClientSecret: "test-secret",
				Endpoint: oauth2.Endpoint{
					TokenURL: tokenURL,
				},
			},
			Token: &oauth2.Token{
				AccessToken:  "test-access-token",
				RefreshToken: "test-refresh-token",
				Expiry:       expiry,
			},
		},
	})
	require.NoError(t, err)
	return configFile
}

type testPrefixCodec struct{}

func (testPrefixCodec) Encode(payloads []*commonpb.Payload) ([]*commonpb.Payload, error) {
	ret := make([]*commonpb.Payload, len(payloads))
	for i, p := range payloads {
		cloned := proto.Clone(p).(*commonpb.Payload)
		if cloned.Metadata == nil {
			cloned.Metadata = map[string][]byte{}
		}
		cloned.Data = append([]byte("prefix-"), cloned.Data...)
		cloned.Metadata["old-encoding"] = cloned.Metadata["encoding"]
		cloned.Metadata["encoding"] = []byte("binary/prefixed")
		ret[i] = cloned
	}
	return ret, nil
}

func (testPrefixCodec) Decode(payloads []*commonpb.Payload) ([]*commonpb.Payload, error) {
	ret := make([]*commonpb.Payload, len(payloads))
	for i, p := range payloads {
		cloned := proto.Clone(p).(*commonpb.Payload)
		if bytes.HasPrefix(cloned.Data, []byte("prefix-")) {
			cloned.Data = bytes.TrimPrefix(cloned.Data, []byte("prefix-"))
			cloned.Metadata["encoding"] = cloned.Metadata["old-encoding"]
			delete(cloned.Metadata, "old-encoding")
		}
		ret[i] = cloned
	}
	return ret, nil
}

type fakeWorkflowServiceServer struct {
	workflowservice.UnimplementedWorkflowServiceServer
	historyEvents []*historypb.HistoryEvent
	mu            sync.Mutex
	lastStartReq  *workflowservice.StartWorkflowExecutionRequest
}

func (f *fakeWorkflowServiceServer) GetWorkflowExecutionHistory(
	_ context.Context,
	_ *workflowservice.GetWorkflowExecutionHistoryRequest,
) (*workflowservice.GetWorkflowExecutionHistoryResponse, error) {
	events := make([]*historypb.HistoryEvent, len(f.historyEvents))
	for i, ev := range f.historyEvents {
		events[i] = proto.Clone(ev).(*historypb.HistoryEvent)
	}
	return &workflowservice.GetWorkflowExecutionHistoryResponse{
		History: &historypb.History{Events: events},
	}, nil
}

func (f *fakeWorkflowServiceServer) StartWorkflowExecution(
	_ context.Context,
	req *workflowservice.StartWorkflowExecutionRequest,
) (*workflowservice.StartWorkflowExecutionResponse, error) {
	f.mu.Lock()
	f.lastStartReq = proto.Clone(req).(*workflowservice.StartWorkflowExecutionRequest)
	f.mu.Unlock()
	return &workflowservice.StartWorkflowExecutionResponse{RunId: "test-run-id"}, nil
}

func startFakeWorkflowGRPCServer(t *testing.T, srv *fakeWorkflowServiceServer) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	grpcSrv := grpc.NewServer()
	workflowservice.RegisterWorkflowServiceServer(grpcSrv, srv)
	go func() { _ = grpcSrv.Serve(lis) }()
	t.Cleanup(grpcSrv.Stop)
	return lis.Addr().String()
}

func makeEncodedHistoryEvents(t *testing.T, count int) []*historypb.HistoryEvent {
	t.Helper()
	codec := testPrefixCodec{}
	events := make([]*historypb.HistoryEvent, count)
	for i := range count {
		plain := &commonpb.Payload{
			Metadata: map[string][]byte{"encoding": []byte("json/plain")},
			Data:     []byte(fmt.Sprintf(`"event-%d"`, i)),
		}
		encoded, err := codec.Encode([]*commonpb.Payload{plain})
		require.NoError(t, err)
		events[i] = &historypb.HistoryEvent{
			EventId:   int64(i + 1),
			EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
			Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{
				ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
					Result: &commonpb.Payloads{Payloads: encoded},
				},
			},
		}
	}
	return events
}

type concurrencyTracker struct {
	inFlight    atomic.Int32
	maxInFlight atomic.Int32
	totalCalls  atomic.Int32
	barrierAt   int32
	delay       time.Duration
	barrierOpen chan struct{}
	barrierOnce sync.Once
}

func newConcurrencyTracker(barrierAt int32, delay time.Duration) *concurrencyTracker {
	return &concurrencyTracker{
		barrierAt:   barrierAt,
		delay:       delay,
		barrierOpen: make(chan struct{}),
	}
}

func (ct *concurrencyTracker) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := ct.inFlight.Add(1)
		for {
			prev := ct.maxInFlight.Load()
			if cur <= prev || ct.maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		ct.totalCalls.Add(1)
		defer ct.inFlight.Add(-1)

		if ct.barrierAt > 0 {
			if cur >= ct.barrierAt {
				ct.barrierOnce.Do(func() { close(ct.barrierOpen) })
			}
			select {
			case <-ct.barrierOpen:
			case <-time.After(3 * time.Second):
			}
		}
		if ct.delay > 0 {
			time.Sleep(ct.delay)
		}
		next.ServeHTTP(w, r)
	})
}

type testCodecHarness struct {
	wfClient    workflowservice.WorkflowServiceClient
	grpcSrv     *fakeWorkflowServiceServer
	newTCPConns atomic.Int32
}

func startTestCodecHarness(
	t *testing.T,
	numEvents int,
	codecConcurrency int,
	handlerWrapper func(codecHandler http.Handler) http.Handler,
	customizeClientOpts ...func(*cliext.ClientOptions),
) *testCodecHarness {
	t.Helper()

	h := &testCodecHarness{}
	codecHandler := converter.NewPayloadCodecHTTPHandler(testPrefixCodec{})
	httpSrv := httptest.NewUnstartedServer(handlerWrapper(codecHandler))
	httpSrv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			h.newTCPConns.Add(1)
		}
	}
	httpSrv.Start()
	t.Cleanup(httpSrv.Close)

	fakeSrv := &fakeWorkflowServiceServer{}
	if numEvents > 0 {
		fakeSrv.historyEvents = makeEncodedHistoryEvents(t, numEvents)
	}
	grpcAddr := startFakeWorkflowGRPCServer(t, fakeSrv)

	clientOpts := cliext.ClientOptions{
		Address:          grpcAddr,
		Namespace:        "test-ns",
		CodecEndpoint:    httpSrv.URL,
		CodecConcurrency: codecConcurrency,
	}
	for _, fn := range customizeClientOpts {
		fn(&clientOpts)
	}

	builder := &cliext.ClientOptionsBuilder{
		CommonOptions: cliext.CommonOptions{DisableConfigFile: true, DisableConfigEnv: true},
		ClientOptions: clientOpts,
	}
	opts, err := builder.Build(t.Context())
	require.NoError(t, err)

	dialOpts := append(opts.ConnectionOptions.DialOptions, grpc.WithTransportCredentials(insecure.NewCredentials()))
	conn, err := grpc.NewClient(grpcAddr, dialOpts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	h.wfClient = workflowservice.NewWorkflowServiceClient(conn)
	h.grpcSrv = fakeSrv
	return h
}

func assertDecodedHistoryEvents(t *testing.T, resp *workflowservice.GetWorkflowExecutionHistoryResponse, numEvents int) {
	t.Helper()
	require.Len(t, resp.GetHistory().GetEvents(), numEvents)
	for i, ev := range resp.GetHistory().GetEvents() {
		payloads := ev.GetActivityTaskCompletedEventAttributes().GetResult().GetPayloads()
		require.Len(t, payloads, 1)
		assert.Equal(t, "json/plain", string(payloads[0].Metadata["encoding"]))
		assert.Equal(t, fmt.Sprintf(`"event-%d"`, i), string(payloads[0].Data))
	}
}

func TestClientOptionsBuilder_RemoteCodec_ConcurrentInboundDecode(t *testing.T) {
	const (
		numEvents          = 48
		expectedMaxConns   = 16
		barrierConcurrency = 8
	)

	var (
		headerCheckMu sync.Mutex
		headerErr     error
	)
	tracker := newConcurrencyTracker(barrierConcurrency, 0)
	h := startTestCodecHarness(t, numEvents, 0, func(codecHandler http.Handler) http.Handler {
		mux := http.NewServeMux()
		mux.Handle("/test-ns/decode", tracker.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Namespace") != "test-ns" ||
				r.Header.Get("Authorization") != "Bearer secret-token" ||
				r.Header.Get("X-Custom") != "payments" {
				headerCheckMu.Lock()
				if headerErr == nil {
					headerErr = fmt.Errorf("unexpected headers: %v", r.Header)
				}
				headerCheckMu.Unlock()
			}
			r.URL.Path = "/decode"
			codecHandler.ServeHTTP(w, r)
		})))
		return mux
	}, func(co *cliext.ClientOptions) {
		co.CodecEndpoint += "/{namespace}"
		co.CodecAuth = "Bearer secret-token"
		co.CodecHeader = []string{"X-Custom=payments"}
	})

	resp, err := h.wfClient.GetWorkflowExecutionHistory(t.Context(), &workflowservice.GetWorkflowExecutionHistoryRequest{
		Namespace: "test-ns",
	})
	require.NoError(t, err)
	require.NoError(t, headerErr)

	assert.Equal(t, int32(numEvents), tracker.totalCalls.Load())
	assert.GreaterOrEqual(t, tracker.maxInFlight.Load(), int32(barrierConcurrency), "expected concurrent /decode calls")
	assert.LessOrEqual(t, tracker.maxInFlight.Load(), int32(expectedMaxConns), "expected concurrency bounded to default limit")
	assert.Less(t, h.newTCPConns.Load(), int32(numEvents), "expected HTTP connections to be pooled and reused")
	assertDecodedHistoryEvents(t, resp, numEvents)
}

func TestClientOptionsBuilder_RemoteCodec_SerialInboundWhenConcurrencyIsOne(t *testing.T) {
	const numEvents = 10

	tracker := newConcurrencyTracker(0, 5*time.Millisecond)
	h := startTestCodecHarness(t, numEvents, 1, tracker.wrap)

	resp, err := h.wfClient.GetWorkflowExecutionHistory(t.Context(), &workflowservice.GetWorkflowExecutionHistoryRequest{
		Namespace: "test-ns",
	})
	require.NoError(t, err)
	assert.Equal(t, int32(numEvents), tracker.totalCalls.Load())
	assert.Equal(t, int32(1), tracker.maxInFlight.Load(), "expected sequential decoding when CodecConcurrency=1")
	assertDecodedHistoryEvents(t, resp, numEvents)
}

func TestClientOptionsBuilder_RemoteCodec_InvalidConcurrency(t *testing.T) {
	t.Run("negative concurrency", func(t *testing.T) {
		builder := &cliext.ClientOptionsBuilder{
			CommonOptions: cliext.CommonOptions{DisableConfigFile: true, DisableConfigEnv: true},
			ClientOptions: cliext.ClientOptions{
				Address:          "localhost:7233",
				Namespace:        "default",
				CodecEndpoint:    "http://localhost:8080",
				CodecConcurrency: -1,
			},
		}
		_, err := builder.Build(t.Context())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid codec concurrency")
	})

	t.Run("explicit zero via flag", func(t *testing.T) {
		var clientOpts cliext.ClientOptions
		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		clientOpts.BuildFlags(fs)
		require.NoError(t, fs.Parse([]string{"--codec-endpoint", "http://localhost:8080", "--codec-concurrency", "0"}))

		builder := &cliext.ClientOptionsBuilder{
			CommonOptions: cliext.CommonOptions{DisableConfigFile: true, DisableConfigEnv: true},
			ClientOptions: clientOpts,
		}
		_, err := builder.Build(t.Context())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid codec concurrency")
	})
}

func TestClientOptionsBuilder_RemoteCodec_SequentialOutboundAndInboundError(t *testing.T) {
	t.Run("outbound encoding remains sequential", func(t *testing.T) {
		tracker := newConcurrencyTracker(0, 5*time.Millisecond)
		h := startTestCodecHarness(t, 0, 0, tracker.wrap)

		_, err := h.wfClient.StartWorkflowExecution(t.Context(), &workflowservice.StartWorkflowExecutionRequest{
			Namespace: "test-ns",
			Input: &commonpb.Payloads{Payloads: []*commonpb.Payload{
				{Metadata: map[string][]byte{"encoding": []byte("json/plain")}, Data: []byte(`"in"`)},
			}},
			Memo: &commonpb.Memo{Fields: map[string]*commonpb.Payload{
				"m1": {Metadata: map[string][]byte{"encoding": []byte("json/plain")}, Data: []byte(`"memo"`)},
			}},
			Header: &commonpb.Header{Fields: map[string]*commonpb.Payload{
				"h1": {Metadata: map[string][]byte{"encoding": []byte("json/plain")}, Data: []byte(`"hdr"`)},
			}},
		})
		require.NoError(t, err)
		assert.Equal(t, int32(3), tracker.totalCalls.Load())
		assert.Equal(t, int32(1), tracker.maxInFlight.Load(), "outbound encoding should remain sequential")

		h.grpcSrv.mu.Lock()
		req := h.grpcSrv.lastStartReq
		h.grpcSrv.mu.Unlock()
		require.NotNil(t, req)
		assert.Equal(t, "binary/prefixed", string(req.GetInput().GetPayloads()[0].Metadata["encoding"]))
		assert.Equal(t, "binary/prefixed", string(req.GetMemo().GetFields()["m1"].Metadata["encoding"]))
		assert.Equal(t, "binary/prefixed", string(req.GetHeader().GetFields()["h1"].Metadata["encoding"]))
	})

	t.Run("inbound decode error propagates cleanly", func(t *testing.T) {
		var callCount atomic.Int32
		h := startTestCodecHarness(t, 20, 0, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if callCount.Add(1) == 5 {
					http.Error(w, "codec failure", http.StatusInternalServerError)
					return
				}
				next.ServeHTTP(w, r)
			})
		})

		_, err := h.wfClient.GetWorkflowExecutionHistory(t.Context(), &workflowservice.GetWorkflowExecutionHistoryRequest{
			Namespace: "test-ns",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "codec failure")
	})
}

func TestClientOptionsBuilder_RemoteCodec_LimitEnforcedAcrossConcurrentRPCs(t *testing.T) {
	t.Run("shared limit across parallel RPCs", func(t *testing.T) {
		const (
			numParallelRPCs  = 6
			eventsPerRPC     = 8
			codecConcurrency = 4
		)

		tracker := newConcurrencyTracker(codecConcurrency, 5*time.Millisecond)
		h := startTestCodecHarness(t, eventsPerRPC, codecConcurrency, tracker.wrap)

		errs := make([]error, numParallelRPCs)
		resps := make([]*workflowservice.GetWorkflowExecutionHistoryResponse, numParallelRPCs)

		var wg sync.WaitGroup
		for i := range numParallelRPCs {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				resps[idx], errs[idx] = h.wfClient.GetWorkflowExecutionHistory(t.Context(), &workflowservice.GetWorkflowExecutionHistoryRequest{
					Namespace: "test-ns",
				})
			}(i)
		}
		wg.Wait()

		for i := range numParallelRPCs {
			require.NoError(t, errs[i])
			assertDecodedHistoryEvents(t, resps[i], eventsPerRPC)
		}

		assert.Equal(t, int32(numParallelRPCs*eventsPerRPC), tracker.totalCalls.Load())
		assert.Equal(t, int32(codecConcurrency), tracker.maxInFlight.Load(), "expected global concurrency capped at CodecConcurrency across parallel RPCs")
	})

	t.Run("serial limit across parallel RPCs when concurrency is 1", func(t *testing.T) {
		const (
			numParallelRPCs = 5
			eventsPerRPC    = 4
		)

		tracker := newConcurrencyTracker(0, 5*time.Millisecond)
		h := startTestCodecHarness(t, eventsPerRPC, 1, tracker.wrap)

		errs := make([]error, numParallelRPCs)
		var wg sync.WaitGroup
		for i := range numParallelRPCs {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, errs[idx] = h.wfClient.GetWorkflowExecutionHistory(t.Context(), &workflowservice.GetWorkflowExecutionHistoryRequest{
					Namespace: "test-ns",
				})
			}(i)
		}
		wg.Wait()

		for i := range numParallelRPCs {
			require.NoError(t, errs[i])
		}
		assert.Equal(t, int32(numParallelRPCs*eventsPerRPC), tracker.totalCalls.Load())
		assert.Equal(t, int32(1), tracker.maxInFlight.Load(), "expected strictly 1 active /decode globally when CodecConcurrency=1")
	})

	t.Run("cancelled context aborts while waiting for shared limiter", func(t *testing.T) {
		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		var firstOnce sync.Once

		h := startTestCodecHarness(t, 1, 1, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				firstOnce.Do(func() {
					close(firstEntered)
					<-releaseFirst
				})
				next.ServeHTTP(w, r)
			})
		})

		rpc1Done := make(chan error, 1)
		go func() {
			_, callErr := h.wfClient.GetWorkflowExecutionHistory(t.Context(), &workflowservice.GetWorkflowExecutionHistoryRequest{
				Namespace: "test-ns",
			})
			rpc1Done <- callErr
		}()
		<-firstEntered

		ctx2, cancel2 := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel2()
		_, err2 := h.wfClient.GetWorkflowExecutionHistory(ctx2, &workflowservice.GetWorkflowExecutionHistoryRequest{
			Namespace: "test-ns",
		})
		require.Error(t, err2)
		assert.ErrorIs(t, err2, context.DeadlineExceeded)

		close(releaseFirst)
		require.NoError(t, <-rpc1Done)
	})

	t.Run("outbound encode is not blocked by inbound concurrency limit", func(t *testing.T) {
		decodeEntered := make(chan struct{})
		releaseDecode := make(chan struct{})
		var decodeOnce sync.Once

		h := startTestCodecHarness(t, 1, 1, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/decode" {
					decodeOnce.Do(func() {
						close(decodeEntered)
						<-releaseDecode
					})
				}
				next.ServeHTTP(w, r)
			})
		})

		decodeDone := make(chan error, 1)
		go func() {
			_, callErr := h.wfClient.GetWorkflowExecutionHistory(t.Context(), &workflowservice.GetWorkflowExecutionHistoryRequest{
				Namespace: "test-ns",
			})
			decodeDone <- callErr
		}()
		<-decodeEntered

		encodeCtx, cancelEncode := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancelEncode()
		_, err := h.wfClient.StartWorkflowExecution(encodeCtx, &workflowservice.StartWorkflowExecutionRequest{
			Namespace: "test-ns",
			Input: &commonpb.Payloads{Payloads: []*commonpb.Payload{
				{Metadata: map[string][]byte{"encoding": []byte("json/plain")}, Data: []byte(`"payload"`)},
			}},
		})
		require.NoError(t, err, "outbound /encode should not be blocked by inbound concurrency limit")

		close(releaseDecode)
		require.NoError(t, <-decodeDone)
	})
}
