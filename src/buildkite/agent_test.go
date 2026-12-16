package buildkite

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAgentAnnotate(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TEST_AGENT_CAPTURE", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "buildkite-agent"), []byte(`#!/bin/sh
printf '%s\n' "$@" > "$TEST_AGENT_CAPTURE/args"
/bin/cat > "$TEST_AGENT_CAPTURE/stdin"
exit "${TEST_AGENT_EXIT:-0}"
`), 0o600))
	require.NoError(t, os.Chmod(filepath.Join(dir, "buildkite-agent"), 0o700))

	const message = "Migration failed\nInspect task logs"

	t.Setenv("TEST_AGENT_EXIT", "0")
	require.NoError(t, (Agent{}).Annotate(t.Context(), message, "error", "migrations-runner"))

	args, err := os.ReadFile(filepath.Join(dir, "args"))
	require.NoError(t, err)
	require.Equal(t, "annotate\n--style\nerror\n--context\nmigrations-runner\n", string(args))

	stdin, err := os.ReadFile(filepath.Join(dir, "stdin"))
	require.NoError(t, err)
	require.Equal(t, message, string(stdin))

	var exitErr *exec.ExitError

	t.Setenv("TEST_AGENT_EXIT", "23")
	require.ErrorAs(t, (Agent{}).Annotate(t.Context(), message, "error", "migrations-runner"), &exitErr)
	require.Equal(t, 23, exitErr.ExitCode())
}
