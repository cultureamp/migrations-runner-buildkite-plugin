package plugin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
	awsinternal "github.com/cultureamp/migrations-runner-buildkite-plugin/aws"
	"github.com/stretchr/testify/require"
)

type fetchTaskConfigFunc func(*Config) error

func (f fetchTaskConfigFunc) Fetch(config *Config) error { return f(config) }

type taskHTTPFunc func(*http.Request) (*http.Response, error)

func (f taskHTTPFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

func TestTaskRunnerOrchestration(t *testing.T) {
	const taskArn = "arn:aws:ecs:us-east-1:123456789012:task/test-cluster/test-task"

	const taskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/migration:1"

	for _, tc := range []struct {
		name          string
		command       string
		wantCommand   []string
		invalidConfig bool
		exitCode      int32
		wantError     string
	}{
		{name: "preserves stored command", wantCommand: []string{"migrate", "up"}},
		{name: "overrides command and reports task failure", command: "migrate check", wantCommand: []string{"migrate", "check"}, exitCode: 7, wantError: "task stopped with a non-zero exit code: 7"},
		{name: "does not launch with invalid configuration", invalidConfig: true, wantError: "failed to retrieve configuration:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string

			client := taskHTTPFunc(func(req *http.Request) (*http.Response, error) {
				target := req.Header.Get("X-Amz-Target")
				calls = append(calls, target)

				var body string

				switch target {
				case "AmazonSSM.GetParameter":
					var input struct {
						Name string `json:"name"`
					}
					require.NoError(t, json.NewDecoder(req.Body).Decode(&input))
					require.Equal(t, "/test/migrations", input.Name)

					body = `{"Parameter":{"Value":"{\"cluster\":\"test-cluster\",\"subnetIds\":[\"subnet-test\"],\"taskDefinitionArn\":\"` + taskDefinition + `\",\"command\":[\"migrate\",\"up\"]}"}}`
					if tc.invalidConfig {
						body = `{"Parameter":{"Value":"invalid JSON"}}`
					}
				case "AmazonEC2ContainerServiceV20141113.RunTask":
					var input ecs.RunTaskInput
					require.NoError(t, json.NewDecoder(req.Body).Decode(&input))
					require.Equal(t, taskDefinition, aws.ToString(input.TaskDefinition))
					require.Equal(t, "test-cluster", aws.ToString(input.Cluster))
					require.NotNil(t, input.Overrides)
					require.Len(t, input.Overrides.ContainerOverrides, 1)
					require.Equal(t, tc.wantCommand, input.Overrides.ContainerOverrides[0].Command)

					body = `{"tasks":[{"taskArn":"` + taskArn + `"}]}`
				case "AmazonEC2ContainerServiceV20141113.DescribeTaskDefinition":
					body = `{"taskDefinition":{"containerDefinitions":[{"name":"migration","logConfiguration":{"options":{"awslogs-group":"migrations","awslogs-stream-prefix":"ecs"}}}]}}`
				case "Logs_20140328.GetLogEvents":
					return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"__type":"AccessDeniedException"}`))}, nil
				default:
					t.Fatalf("unexpected AWS operation %q", target)
				}

				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})

			fetcher := fetchTaskConfigFunc(func(config *Config) error {
				*config = Config{ParameterName: "/test/migrations", Command: tc.command, TimeOut: 45}
				return nil
			})
			waiter := func(_ context.Context, _ awsinternal.EcsWaiterAPI, arn string, timeout int) (*ecs.DescribeTasksOutput, error) {
				calls = append(calls, "wait")

				require.Equal(t, taskArn, arn)
				require.Equal(t, 45, timeout)

				return &ecs.DescribeTasksOutput{Tasks: []types.Task{{
					TaskArn: aws.String(taskArn), TaskDefinitionArn: aws.String(taskDefinition),
					Containers: []types.Container{{ExitCode: aws.Int32(tc.exitCode)}},
				}}}, nil
			}

			err := (TaskRunnerPlugin{}).run(t.Context(), fetcher, waiter, func(context.Context, ...func(*awsconfig.LoadOptions) error) (aws.Config, error) {
				return aws.Config{Region: "us-east-1", Credentials: aws.AnonymousCredentials{}, HTTPClient: client}, nil
			})
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}

			if tc.invalidConfig {
				require.Equal(t, []string{"AmazonSSM.GetParameter"}, calls)
			} else {
				require.Equal(t, []string{"AmazonSSM.GetParameter", "AmazonEC2ContainerServiceV20141113.RunTask", "wait", "AmazonEC2ContainerServiceV20141113.DescribeTaskDefinition", "Logs_20140328.GetLogEvents"}, calls)
			}
		})
	}
}
