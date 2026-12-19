package temporalcli_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/api/workflowservice/v1"
	"google.golang.org/grpc"
)

func (s *SharedServerSuite) TestList_PageSizeRespectsLimit() {
	commands := []struct {
		name string
		args []string
	}{
		{"workflow", []string{"workflow", "list"}},
		{"archived-workflow", []string{"workflow", "list", "--archived"}},
		{"activity", []string{"activity", "list"}},
		{"nexus-operation", []string{"nexus", "operation", "list"}},
	}
	cases := []struct {
		name string
		args []string
		want int32
	}{
		{"server-default", nil, 0},
		{"limit-only", []string{"--limit", "3"}, 3},
		{"explicit-zero-page", []string{"--limit", "3", "--page-size", "0"}, 3},
		{"smaller-page", []string{"--limit", "3", "--page-size", "2"}, 2},
		{"larger-page", []string{"--limit", "3", "--page-size", "5"}, 3},
		{"page-only", []string{"--page-size", "5"}, 5},
	}
	for _, command := range commands {
		for _, tc := range cases {
			s.T().Run(fmt.Sprintf("%s/%s", command.name, tc.name), func(t *testing.T) {
				h := NewCommandHarness(t)
				seen := false
				h.Options.AdditionalClientGRPCDialOptions = []grpc.DialOption{
					grpc.WithChainUnaryInterceptor(func(ctx context.Context, method string, req, reply any,
						cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
						switch r := req.(type) {
						case *workflowservice.ListWorkflowExecutionsRequest:
							require.Equal(t, tc.want, r.GetPageSize())
						case *workflowservice.ListArchivedWorkflowExecutionsRequest:
							require.Equal(t, tc.want, r.GetPageSize())
						case *workflowservice.ListActivityExecutionsRequest:
							require.Equal(t, tc.want, r.GetPageSize())
						case *workflowservice.ListNexusOperationExecutionsRequest:
							require.Equal(t, tc.want, r.GetPageSize())
						default:
							return invoker(ctx, method, req, reply, cc, opts...)
						}
						seen = true
						return nil
					}),
				}
				args := append([]string{}, command.args...)
				args = append(args, "--address", s.Address())
				args = append(args, tc.args...)
				require.NoError(t, h.Execute(args...).Err)
				require.True(t, seen, "list request was not sent")
			})
		}
	}
}
