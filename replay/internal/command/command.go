// Package command owns the single Cobra command tree, process I/O and error
// reporting. Business packages receive typed options and never parse argv.
package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/application"
	"github.com/zoumo/agent-sdk-go/replay/internal/catalogview"
	"github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
	"github.com/zoumo/agent-sdk-go/replay/internal/official"
	"github.com/zoumo/agent-sdk-go/replay/internal/version"
)

type IO struct{ In, Out, Err *os.File }

func Execute(ctx context.Context, args []string, streams IO) int {
	root := New(streams) //nolint:contextcheck // Cobra propagates ctx via ExecuteContext; RunPeer manages child signal grace periods itself.
	root.SetArgs(internalArgs(args))
	err := root.ExecuteContext(ctx)
	if err == nil {
		return 0
	}
	fmt.Fprintln(streams.Err, "agent-replay:", err)
	return 1
}

func New(streams IO) *cobra.Command {
	root := &cobra.Command{
		Use:           "agent-replay",
		Short:         "Prepare, record, verify, mock and export SDK protocol fixtures",
		Version:       version.String(),
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) != 0 {
				return fmt.Errorf("unknown command %q", args[0])
			}
			return c.Help()
		},
	}
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.Err)
	root.SetVersionTemplate("agent-replay {{.Version}}\n")
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(
		prepareCommand(),
		resolveCommand(),
		catalogCommand(),
		exportCommand(),
		versionCommand(),
		peerCommand(streams),
	)
	agent := &cobra.Command{Use: "agent", Short: "Native Agent protocol peers", Args: cobra.NoArgs}
	agent.AddCommand(recordCommand(streams), mockCommand(streams))
	root.AddCommand(agent)
	officialCommands := &cobra.Command{Use: "official", Short: "Official SDK orchestration", Args: cobra.NoArgs}
	officialCommands.AddCommand(officialRecordCommand(), verifyCommand())
	root.AddCommand(officialCommands)
	registerGenerate(root, streams)
	return root
}

func versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the executable version",
		Args:  cobra.NoArgs,
		Run: func(c *cobra.Command, _ []string) {
			c.Print("agent-replay " + version.String() + "\n")
		},
	}
}

func exportCommand() *cobra.Command {
	var fixtureDir, output string
	c := &cobra.Command{
		Use:   "export [flags]",
		Short: "Export the complete current recording",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return application.Export(application.ExportOptions{FixtureDir: fixtureDir, Output: output})
		},
	}
	c.Flags().StringVar(&fixtureDir, "fixture-dir", "", "prepared fixture directory")
	c.Flags().StringVar(&output, "output", "", "new recording directory outside fixture")
	return c
}

func catalogCommand() *cobra.Command {
	var options catalogview.Options
	c := &cobra.Command{
		Use:   "catalog [flags]",
		Short: "Browse behaviors, admission requirements, and SDK coverage as Markdown",
		Args:  cobra.NoArgs,
	}
	c.Flags().StringVar(&options.Query, "query", "", "behavior title, key, variant selector, or legacy case ID")
	c.Flags().StringVar(&options.Provider, "agent", "", "limit the coverage view to one provider")
	c.Flags().StringVar(&options.CoveragePath, "coverage", "", "full-matrix simulation coverage.json")
	c.Flags().StringVar(&options.SDKRevision, "sdk-revision", "", "full SDK Git SHA required when reading a coverage report")
	c.RunE = func(c *cobra.Command, _ []string) error {
		snapshot, err := lifecycle.EmbeddedBehaviors()
		if err != nil {
			return err
		}
		view, err := catalogview.Render(snapshot, options)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(c.OutOrStdout(), view)
		return err
	}
	return c
}

func resolveCommand() *cobra.Command {
	var provider, selector, variant string
	c := &cobra.Command{
		Use:   "resolve [flags]",
		Short: "Show the contract and material for a behavior selection",
		Args:  cobra.NoArgs,
	}
	c.Flags().StringVar(&provider, "agent", "", "agent type: antigravity, codex, claude, or pi")
	c.Flags().StringVar(&selector, "case", "", "behavior key, qualified case[variant], or unambiguous legacy ID")
	c.Flags().StringVar(&variant, "variant", "", "variant of the selected behavior")
	c.RunE = func(c *cobra.Command, _ []string) error {
		selected, err := lifecycle.ResolveBehavior(provider, selector, variant)
		if err != nil {
			return err
		}
		out := json.NewEncoder(c.OutOrStdout())
		out.SetIndent("", "  ")
		return out.Encode(selected)
	}
	return c
}

func prepareCommand() *cobra.Command {
	var o application.PrepareOptions
	c := &cobra.Command{
		Use:   "prepare [flags]",
		Short: "Create a prepared test fixture",
		Args:  cobra.NoArgs,
	}
	c.Flags().StringVar(&o.FixtureDir, "fixture-dir", "", "new persistent fixture directory")
	c.Flags().StringVar(&o.Agent, "agent", "", "agent type: antigravity, codex, claude, or pi")
	c.Flags().StringVar(&o.Case, "case", "", "behavior key, qualified case[variant], or unambiguous legacy ID")
	c.Flags().StringVar(&o.BaselineCase, "baseline-case", "", "builtin historical driver case ID for frozen recording verification")
	c.Flags().StringVar(&o.Variant, "variant", "", "variant of the selected behavior")
	c.Flags().StringVar(&o.Plan, "plan", "", "consumer plan file")
	c.Flags().StringVar(&o.Recording, "recording", "", "existing recording directory")
	c.Flags().StringVar(&o.Model, "model", "", "native model")
	c.Flags().StringVar(&o.InitialModel, "initial-model", "", "initial model for a model-change case")
	c.Flags().StringVar(&o.HistorySeed, "history-seed", "", "saved native history seed directory")
	c.Flags().Int64Var(&o.ProtocolBytes, "protocol-bytes", 0, "total protocol byte limit; zero uses material defaults")
	c.Flags().Int64Var(&o.StderrBytes, "stderr-bytes", 0, "native stderr byte limit; zero uses material defaults")
	c.Flags().Int64Var(&o.MaxFrames, "max-frames", 0, "frame limit; zero uses material defaults")
	c.Flags().Int64Var(&o.MaxFrameBytes, "max-frame-bytes", 0, "maximum native frame bytes; zero uses material defaults")
	c.RunE = func(c *cobra.Command, _ []string) error {
		_, err := application.Prepare(o)
		return err
	}
	return c
}

func recordCommand(streams IO) *cobra.Command {
	o := application.RecordOptions{ResultFD: -1}
	c := &cobra.Command{
		Use:   "record [flags] [-- ARG ...]",
		Short: "Record a native Agent interaction in a prepared fixture",
		Args:  cobra.ArbitraryArgs,
	}
	c.Flags().StringVar(&o.FixtureDir, "fixture-dir", "", "prepared fixture directory")
	c.Flags().StringVar(&o.Command, "cmd", "", "absolute native Agent executable")
	c.Flags().StringVar(&o.Connection, "connection", "main", "declared record connection")
	c.Flags().DurationVar(&o.ConnectTimeout, "connect-timeout", 0, "retry unavailable remote connections for this duration")
	c.Flags().StringVar(&o.URL, "url", "", "existing authenticated ws/wss endpoint (excludes --cmd and native arguments)")
	c.Flags().StringVar(&o.TokenFile, "token-file", "", "private bearer-token file for --url (never persisted)")
	c.Flags().DurationVar(&o.Timeout, "timeout", 0, "whole-action timeout; zero disables it")
	c.Flags().IntVar(&o.ResultFD, "result-fd", -1, "Inherited execution result notification descriptor (>=3)")
	c.RunE = func(c *cobra.Command, args []string) error {
		if o.URL == "" && (c.ArgsLenAtDash() != 0 || len(args) == 0) {
			return errors.New("local record requires --cmd and native arguments after --")
		}
		if o.URL != "" && (c.Flags().Changed("cmd") || c.ArgsLenAtDash() >= 0 || len(args) != 0) {
			return errors.New("remote target excludes --cmd and native arguments")
		}
		o.NativeArgs = append([]string(nil), args...)
		_, err := application.Record(c.Context(), o, application.Streams{In: streams.In, Out: streams.Out, Err: streams.Err})
		return err
	}
	return c
}

func officialRecordCommand() *cobra.Command {
	var o official.RecordOptions
	c := &cobra.Command{
		Use:   "record [flags] [-- ARG ...]",
		Short: "Record a native Agent interaction in a prepared fixture",
		Args:  cobra.ArbitraryArgs,
	}
	c.Flags().StringVar(&o.FixtureDir, "fixture-dir", "", "prepared fixture directory")
	c.Flags().StringVar(&o.Command, "cmd", "", "absolute native Agent executable")
	c.Flags().DurationVar(&o.ConnectTimeout, "connect-timeout", 0, "retry unavailable remote connections for this duration")
	c.Flags().StringVar(&o.URL, "url", "", "existing authenticated ws/wss endpoint (excludes --cmd and native arguments)")
	c.Flags().StringVar(&o.TokenFile, "token-file", "", "private bearer-token file for --url (never persisted)")
	c.Flags().DurationVar(&o.Timeout, "timeout", 0, "whole-action timeout; zero disables it")
	c.RunE = func(c *cobra.Command, args []string) error {
		if o.URL == "" && (c.ArgsLenAtDash() != 0 || len(args) == 0) {
			return errors.New("local record requires --cmd and native arguments after --")
		}
		if o.URL != "" && (c.Flags().Changed("cmd") || c.ArgsLenAtDash() >= 0 || len(args) != 0) {
			return errors.New("remote target excludes --cmd and native arguments")
		}
		if !filepath.IsAbs(o.FixtureDir) {
			return errors.New("--fixture-dir must be absolute")
		}
		if o.Timeout < 0 || o.ConnectTimeout < 0 {
			return errors.New("timeouts must be nonnegative")
		}
		if o.ConnectTimeout > 0 && o.URL == "" {
			return errors.New("connect-timeout requires a remote target")
		}
		o.NativeArgs = append([]string(nil), args...)
		return official.Record(c.Context(), o)
	}
	return c
}

func verifyCommand() *cobra.Command {
	var o official.VerifyOptions
	c := &cobra.Command{
		Use:   "verify [flags]",
		Short: "Verify material in a prepared fixture",
		Args:  cobra.NoArgs,
	}
	c.Flags().StringVar(&o.FixtureDir, "fixture-dir", "", "prepared fixture directory")
	c.Flags().DurationVar(&o.Timeout, "timeout", 0, "whole-task timeout; zero disables it")
	c.Flags().StringVar(&o.Index, "index", "", "optional fixed index: qualify and atomically adopt after verification")
	c.Flags().StringVar(&o.Scenarios, "scenarios", "", "behavior driver directory for admission (default: index sibling ../behavior)")
	c.Flags().StringVar(&o.Archive, "archive", "", "private admission archive (default: persistent data directory)")
	c.RunE = func(c *cobra.Command, _ []string) error {
		if o.FixtureDir == "" {
			return errors.New("verify requires --fixture-dir")
		}
		if !filepath.IsAbs(o.FixtureDir) {
			return errors.New("--fixture-dir must be an absolute path")
		}
		return official.Verify(c.Context(), o)
	}
	return c
}

func mockCommand(streams IO) *cobra.Command {
	return newMockCommand(streams)
}

func peerCommand(streams IO) *cobra.Command {
	var o tool.PeerOptions
	c := &cobra.Command{
		Use:    "internal-peer",
		Short:  "Launch one declared peer process",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE: func(c *cobra.Command, args []string) error {
			if o.Request == "" {
				return errors.New("peer requires --request")
			}
			o.In, o.Out, o.Err = streams.In, streams.Out, streams.Err
			return tool.RunPeer(o)
		},
	}
	c.Flags().StringVar(&o.Request, "request", "", "peer command file")
	c.Flags().StringVar(&o.Results, "results", "", "execution notification evidence for a public agent command")
	c.Flags().StringVar(&o.Lifecycle, "lifecycle", "", "supervised child exit evidence")
	return c
}

func internalArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	// Normalize the hidden process-interface spellings. The single Cobra root
	// still owns command selection, validation and handler execution.
	switch args[0] {
	case "--internal-peer":
		return append([]string{"internal-peer"}, args[1:]...)
	default:
		return args
	}
}
