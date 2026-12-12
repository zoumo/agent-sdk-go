package claude

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"

	"github.com/zoumo/agent-sdk-go/internal/queue"
)

const (
	// MinimumCLIVersion is the oldest stable native CLI accepted for Open,
	// Resume and attachment startup.
	MinimumCLIVersion = "2.1.341"
	// MinimumSessionDataVersion is the oldest native version whose saved
	// session relationships and usage evidence remain supported. It is not a
	// launch floor.
	MinimumSessionDataVersion = "2.1.293"
)

var (
	minimumCLIVersion              = semver.MustParse(MinimumCLIVersion)
	minimumSessionDataVersion      = semver.MustParse(MinimumSessionDataVersion)
	minimumSessionDataVersionLabel = minimumSessionDataVersion.String()
)

type CLIVersionError struct {
	Version string
	Minimum string
}

func (e *CLIVersionError) Error() string {
	if e.Version == "" {
		return "claude: could not confirm CLI version; requires stable CLI >= " + e.Minimum
	}
	return fmt.Sprintf("claude: CLI %s is unsupported; requires stable CLI >= %s", e.Version, e.Minimum)
}

func (e *CLIVersionError) Unwrap() error { return ErrUnsupported }

func ValidateCLIVersion(version string) error {
	_, err := parseCLIVersion(version)
	return err
}

func CheckCLIVersion(ctx context.Context, options Options) (string, error) {
	if ctx == nil {
		return "", queue.ErrNilContext
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	env, err := options.launchEnvironment()
	if err != nil {
		return "", err
	}
	version, err := checkCLIVersion(ctx, options, env)
	if err != nil {
		return "", err
	}
	return version.String(), nil
}

func checkCLIVersion(ctx context.Context, options Options, env []string) (*semver.Version, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cliPath := options.CLIPath
	if cliPath == "" {
		cliPath = "claude"
	}
	var output versionOutput
	command := exec.CommandContext(queryCtx, cliPath, append(slices.Clone(options.Args), "--version")...)
	command.Dir, command.Env = options.WorkDir, env
	command.Stdout = &output
	command.WaitDelay = time.Second
	prepareProcess(command)
	command.Cancel = func() error { return terminateProcess(command, true) }
	if err := command.Run(); err != nil {
		return nil, &Error{Op: "version", Err: errors.Join(err, queryCtx.Err())}
	}
	if output.truncated {
		return nil, &CLIVersionError{Minimum: MinimumCLIVersion}
	}
	return parseCLIVersion(string(output.data))
}

func parseCLIVersion(output string) (*semver.Version, error) {
	return parseCLIVersionAtLeast(output, minimumCLIVersion)
}

func parseCLIVersionAtLeast(output string, minimum *semver.Version) (*semver.Version, error) {
	value := strings.TrimSpace(output)
	value = strings.TrimSuffix(value, " (Claude Code)")
	value = strings.TrimPrefix(value, "v")
	version, err := semver.StrictNewVersion(value)
	if err != nil {
		return nil, &CLIVersionError{Minimum: minimum.String()}
	}
	if version.Prerelease() != "" || version.LessThan(minimum) {
		return nil, &CLIVersionError{Version: version.String(), Minimum: minimum.String()}
	}
	return version, nil
}

// SupportsSessionDataVersion reports whether version is stable and within the
// native versions whose saved session relationships and usage evidence are
// supported. Launch startup still requires MinimumCLIVersion.
func SupportsSessionDataVersion(version string) bool {
	_, err := parseCLIVersionAtLeast(version, minimumSessionDataVersion)
	return err == nil
}

type versionOutput struct {
	data      []byte
	truncated bool
}

func (o *versionOutput) Write(data []byte) (int, error) {
	remaining := (4 << 10) - len(o.data)
	o.data = append(o.data, data[:min(len(data), remaining)]...)
	o.truncated = o.truncated || len(data) > remaining
	return len(data), nil
}
