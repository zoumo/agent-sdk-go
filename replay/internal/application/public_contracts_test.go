package application_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/replay/internal/application"
)

func TestPrepareRejectsInvalidInput(t *testing.T) {
	root := t.TempDir()
	existing := filepath.Join(root, "existing")
	require.NoError(t, os.Mkdir(existing, 0o700))
	for _, test := range []struct {
		name    string
		options application.PrepareOptions
		want    string
	}{
		{
			name: "missing fixture",
			want: "prepare requires --fixture-dir",
		},
		{
			name:    "relative fixture",
			options: application.PrepareOptions{FixtureDir: "relative"},
			want:    "--fixture-dir must be an absolute path",
		},
		{
			name:    "negative limit",
			options: application.PrepareOptions{FixtureDir: filepath.Join(root, "new"), ProtocolBytes: -1},
			want:    "prepare limits must be nonnegative",
		},
		{
			name:    "existing fixture",
			options: application.PrepareOptions{FixtureDir: existing},
			want:    "--fixture-dir already exists: " + existing,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := application.Prepare(test.options)
			require.EqualError(t, err, test.want)
		})
	}
}

func TestExportRequiresAbsolutePaths(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		name    string
		options application.ExportOptions
	}{
		{name: "missing paths"},
		{name: "relative output", options: application.ExportOptions{FixtureDir: root, Output: "relative"}},
		{name: "relative fixture", options: application.ExportOptions{FixtureDir: "relative", Output: filepath.Join(root, "output")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.EqualError(t, application.Export(test.options), "export requires absolute --fixture-dir and --output paths")
		})
	}
}

func TestRecordRejectsInvalidInput(t *testing.T) {
	root := t.TempDir()
	fixtureDir := filepath.Join(root, "fixture")
	command := filepath.Join(root, "agent")
	require.NoError(t, os.WriteFile(command, []byte("#!/bin/sh\nexit 0\n"), 0o700))
	valid := application.RecordOptions{
		FixtureDir: fixtureDir,
		Command:    command,
		NativeArgs: []string{"app-server"},
		ResultFD:   -1,
	}
	for _, test := range []struct {
		name   string
		mutate func(*application.RecordOptions)
		want   string
	}{
		{
			name:   "missing local arguments",
			mutate: func(o *application.RecordOptions) { o.NativeArgs = nil },
			want:   "local record requires --cmd and native arguments after --",
		},
		{
			name: "remote command",
			mutate: func(o *application.RecordOptions) {
				o.URL = "ws://example.invalid"
			},
			want: "remote target excludes --cmd and native arguments",
		},
		{
			name: "remote native arguments",
			mutate: func(o *application.RecordOptions) {
				o.URL, o.Command = "ws://example.invalid", ""
			},
			want: "remote target excludes --cmd and native arguments",
		},
		{
			name:   "relative fixture",
			mutate: func(o *application.RecordOptions) { o.FixtureDir = "relative" },
			want:   "--fixture-dir must be absolute",
		},
		{
			name:   "negative timeout",
			mutate: func(o *application.RecordOptions) { o.Timeout = -time.Second },
			want:   "timeouts must be nonnegative",
		},
		{
			name:   "local connect timeout",
			mutate: func(o *application.RecordOptions) { o.ConnectTimeout = time.Second },
			want:   "connect-timeout requires a remote target",
		},
		{
			name:   "result descriptor",
			mutate: func(o *application.RecordOptions) { o.ResultFD = 2 },
			want:   "result-fd must be >=3",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := valid
			options.NativeArgs = append([]string(nil), valid.NativeArgs...)
			test.mutate(&options)
			_, err := application.Record(t.Context(), options, application.Streams{})
			require.EqualError(t, err, test.want)
		})
	}
}

func TestRecordRequiresStreamsBeforeExecution(t *testing.T) {
	root := t.TempDir()
	command := filepath.Join(root, "agent")
	require.NoError(t, os.WriteFile(command, []byte("#!/bin/sh\nexit 0\n"), 0o700))
	options := application.RecordOptions{
		FixtureDir: filepath.Join(root, "fixture"),
		Command:    command,
		NativeArgs: []string{"app-server"},
		ResultFD:   -1,
	}
	_, err := application.Record(t.Context(), options, application.Streams{})
	require.EqualError(t, err, "record requires input, output and error streams")
}

func TestMockRejectsInvalidInput(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		name    string
		options application.MockOptions
		want    string
	}{
		{
			name:    "result descriptor",
			options: application.MockOptions{ResultFD: 2, ProgressFD: -1},
			want:    "result-fd must be >=3",
		},
		{
			name:    "shared notification descriptor",
			options: application.MockOptions{ResultFD: 3, ProgressFD: 3},
			want:    "result-fd and progress-fd must use separate descriptors",
		},
		{
			name:    "missing fixture",
			options: application.MockOptions{ResultFD: -1, ProgressFD: -1},
			want:    "mock requires --fixture-dir",
		},
		{
			name:    "relative fixture",
			options: application.MockOptions{FixtureDir: "relative", ResultFD: -1, ProgressFD: -1},
			want:    "--fixture-dir must be an absolute path",
		},
		{
			name:    "negative timeout",
			options: application.MockOptions{FixtureDir: filepath.Join(root, "fixture"), Timeout: -time.Second, ResultFD: -1, ProgressFD: -1},
			want:    "mock timeout must be nonnegative",
		},
		{
			name:    "progress descriptor",
			options: application.MockOptions{FixtureDir: filepath.Join(root, "fixture"), ResultFD: -1, ProgressFD: 2},
			want:    "progress-fd must be >=3",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := application.Mock(t.Context(), test.options, application.Streams{})
			require.EqualError(t, err, test.want)
		})
	}
}

func TestMockRequiresStreamsBeforeExecution(t *testing.T) {
	options := application.MockOptions{FixtureDir: filepath.Join(t.TempDir(), "fixture"), ResultFD: -1, ProgressFD: -1}
	_, err := application.Mock(t.Context(), options, application.Streams{})
	require.EqualError(t, err, "mock requires input, output and error streams")
}
