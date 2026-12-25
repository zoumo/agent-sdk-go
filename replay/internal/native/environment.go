package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/zoumo/agent-sdk-go/internal/antigravityconfig"
	"github.com/zoumo/agent-sdk-go/internal/claudeconfig"
	"github.com/zoumo/agent-sdk-go/internal/confighome"
	"github.com/zoumo/agent-sdk-go/internal/piconfig"
	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
	"github.com/zoumo/agent-sdk-go/replay/internal/protocol"
)

func PrepareNative(ctx context.Context, o *Options, plan tool.Object, root string) error {
	isolatedFailure := corpus.LoopbackModelFailure(plan)
	if isolatedFailure {
		if err := prepareModelFailureOptions(o, plan); err != nil {
			return err
		}
	}
	if o.CLI == "" {
		o.CLI = tool.Str(plan["cli"])
	}
	if o.CLI == "" {
		o.CLI = tool.Str(plan["provider"])
	}
	cli, err := tool.AbsoluteExecutable(o.CLI)
	if err != nil {
		return err
	}
	plan["cli"] = cli
	delete(plan, "cliVersion")
	if data, e := os.ReadFile(cli); e == nil {
		sum := sha256.Sum256(data)
		plan["cliSHA256"] = hex.EncodeToString(sum[:])
	} else {
		return e
	}
	if o.Model != "" {
		plan["model"] = o.Model
	}
	delete(plan, "initialModel")
	if o.InitialModel != "" {
		if o.InitialModel == tool.Str(plan["model"]) || tool.Str(plan["model"]) == "" {
			return errors.New("initial model requires a different explicit target model")
		}
		plan["initialModel"] = o.InitialModel
	}
	var version bytes.Buffer
	probe := exec.CommandContext(context.WithoutCancel(ctx), cli, "--version")
	probe.Stdout = &version
	probe.Dir = root
	if isolatedFailure || corpus.AntigravityOfficialLogin(plan) {
		probe.Env = []string{"PATH=" + o.RuntimeEnv["PATH"], "HOME=" + o.RuntimeEnv["HOME"], "TMPDIR=" + o.RuntimeEnv["TMPDIR"]}
	} else if plan["provider"] == "claude" {
		probe.Env = confighome.Entries(claudeProcessEnvironment(root))
	} else if plan["provider"] == "pi" || plan["provider"] == "antigravity" {
		probe.Env = confighome.Entries(piAntigravityProcessDefaults(plan, root))
	}
	var trackingErr error
	track := func(state string, pid int) error {
		if o.ProbeProcess != nil {
			trackingErr = o.ProbeProcess(state, pid)
		}
		return trackingErr
	}
	if err := track("launching", 0); err != nil {
		return err
	}
	probeErr := tool.WaitDriver(ctx, probe, func(pid int) error { return track("started", pid) })
	if probe.Process == nil {
		probeErr = errors.Join(probeErr, track("not-started", 0))
	}
	if probe.Process != nil {
		pid := probe.Process.Pid
		if err := tool.WaitProcessGroup(pid); err != nil {
			return errors.Join(probeErr, err)
		}
		if err := track("stopped", pid); err != nil {
			return errors.Join(probeErr, err)
		}
	}
	if trackingErr != nil {
		return errors.Join(probeErr, trackingErr)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if probeErr == nil {
		plan["cliVersion"] = strings.TrimSpace(version.String())
	}
	provider := tool.Str(plan["provider"])
	profile := tool.Str(plan["driverProfile"])
	params := tool.Obj(tool.Obj(plan["scenario"])["parameters"])
	backgroundGate := plan["caseId"] == "SDK-CASE-019" && profile == "background-children" && params["childTools"] == "inherited-dynamic-v2"
	if o.InitialModel != "" {
		configuration := tool.Obj(tool.Obj(plan["scenario"])["configuration"])
		timing := tool.Str(params["configurationTiming"])
		modelSetting := params["setting"] == "model"
		if timing == "" && tool.Str(configuration["modelSource"]) != "" {
			timing, modelSetting = tool.Str(configuration["timing"]), true
		}
		heldPiApproval := provider == "pi" && plan["caseId"] == "SDK-CASE-012"
		if !heldPiApproval && (!modelSetting || (timing != "before-first-input" && timing != "between-inputs" && timing != "during-execution")) {
			return errors.New("initial model is only valid for model-change recordings")
		}
	}
	args := tool.Strings(plan["args"])
	if len(args) == 0 {
		switch provider {
		case "codex":
			args = codexNativeArgs(profile, params)
		case "antigravity":
			args = []string{"acp", "--stdio", "--disable-telemetry"}
		case "pi":
			args = []string{"--mode", "rpc"}
		default:
			args, err = claudeNativeArgs(profile, params)
			if err != nil {
				return err
			}
		}
	} else if provider == "codex" && protocol.ValidateNativeArgs(provider, args) == nil {
		args = append(args, codexCaseArgs(profile, params)...)
	} else if provider == "claude" && protocol.ValidateNativeArgs(provider, args) == nil {
		caseArgs, err := claudeCaseArgs(profile, params)
		if err != nil {
			return err
		}
		args = append(args, caseArgs...)
	}
	if provider == "claude" {
		args, err = prepareClaudeArgs(plan, args, profile)
		if err != nil {
			return err
		}
	}
	if isolatedFailure {
		plan["modelBackend"] = "loopback"
		if provider == "pi" {
			args = append(args, "--provider", "fixture065", "--offline", "--no-mcp", "--no-tools", "--no-session")
		}
	}
	if provider == "pi" {
		model := tool.Str(plan["model"])
		if initial := tool.Str(plan["initialModel"]); initial != "" {
			model = initial
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		if plan["caseId"] == "SDK-CASE-027" {
			args = append(args, "--thinking", tool.Str(params["effort"]))
		}
	}
	// The resume probe inherits the prepared argv before adding its session ID.
	if profile == "ordinary-resume" {
		switch provider {
		case "claude":
			args = append(args, "--effort", "medium")
		case "pi":
			// The recording model only exposes max in its thinking level map.
			args = append(args, "--thinking", "max")
		}
	}
	plan["args"] = args
	plan["stdinEOFAction"] = StdinEOFAction(provider, plan, plan["stdinEOFAction"] == "interrupt")
	if profile == "children" || profile == "background-children" {
		if err := tool.WriteFiles(tool.Str(plan["project"]), tool.Object{"child-fixture.txt": "SYNTHETIC_CHILD_TOKEN\n"}); err != nil {
			return err
		}
		if provider == "codex" {
			if err := prepareCodexChildFixture(root, backgroundGate); err != nil {
				return err
			}
		}
	}
	env := map[string]string{}
	if isolatedFailure || len(o.RuntimeEnv) > 0 {
		maps.Copy(env, o.RuntimeEnv)
	} else {
		env = confighome.Select(nativeEnvironmentNames(provider), os.LookupEnv)
	}
	if !isolatedFailure && o.Config != "" && provider == "claude" {
		target := filepath.Join(root, "config")
		selected, err := claudeconfig.Import(o.Config, claudeconfig.Targets{Config: target, Private: target}, env, claudeconfig.SettingsFirst)
		if err != nil {
			return err
		}
		for _, name := range claudeconfig.EnvironmentNames() {
			delete(env, name)
		}
		maps.Copy(env, selected)
		if len(o.RuntimeEnv) > 0 {
			o.RuntimeEnv = env
		}
	}
	if !isolatedFailure && o.Config != "" && provider == "codex" {
		configSource := filepath.Join(o.Config, "config.toml")
		configTarget := filepath.Join(root, "config", "config.toml")
		for _, name := range []string{"config.toml", "auth.json"} {
			source := filepath.Join(o.Config, name)
			if _, e := os.Stat(source); os.IsNotExist(e) {
				continue
			} else if e != nil {
				return e
			}
			if err := tool.CopyFile(source, filepath.Join(root, "config", name)); err != nil {
				return err
			}
		}
		if err := filterCodexConfig(configTarget); err != nil {
			return err
		}
		if err := codexAuthEnvironment(configTarget, env); err != nil {
			return err
		}
		if err := copyCodexModelCatalog(configSource, configTarget, filepath.Join(root, "config", "model-catalog.json")); err != nil {
			return err
		}
	}
	if provider == "codex" && params["nativeFileTool"] == "apply_patch" {
		if err := prepareCodexFileTool(root, plan); err != nil {
			return err
		}
	}
	if provider == "codex" {
		if err := prepareCodexIsolation(root, plan); err != nil {
			return err
		}
		if backgroundGate {
			if err := prepareCodexChildGate(root); err != nil {
				return err
			}
		}
		switch profile {
		case "mcp-tool-approval":
			if err := prepareCodexMCPApprovalFixture(root); err != nil {
				return err
			}
		case "standalone-elicitation":
			if err := prepareCodexMCPElicitationFixture(root, params); err != nil {
				return err
			}
		}
	}
	if provider == "antigravity" {
		if corpus.AntigravityOfficialLogin(plan) {
			env = antigravityconfig.WithoutGeminiAuthentication(env)
		}
		if plan["caseId"] == "SDK-CASE-044" && profile == "ordinary-resume" {
			// The official driver sets and reads back this effort on the resume connection.
			plan["reasoningEffort"] = "medium"
		}
		if plan["caseId"] == "SDK-CASE-040" {
			config := filepath.Join(root, "home", ".gemini", "antigravity-cli")
			if err := os.MkdirAll(config, 0o700); err != nil {
				return err
			}
			if err := tool.WriteJSON(filepath.Join(config, "settings.json"), tool.Object{
				"toolPermission": "strict",
				"permissions":    tool.Object{"ask": []string{"*read_marker*"}},
			}); err != nil {
				return err
			}
		}
		if err := prepareAntigravityFileApproval(root, tool.Str(plan["caseId"])); err != nil {
			return err
		}
		plan["modelBackend"] = "google"
		if endpoint := env[antigravityconfig.Endpoint]; endpoint != "" {
			parsed, err := url.Parse(endpoint)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
				return errors.New("invalid Antigravity model endpoint")
			}
			plan["modelBackend"] = "custom"
			if host := parsed.Hostname(); host == "localhost" || net.ParseIP(host).IsLoopback() {
				plan["modelBackend"] = "loopback"
			}
		}
	}
	plan["recordingIsolation"] = isolatedRecording
	// No arbitrary source HOME, dependency installation or SDK version probes.
	persisted := confighome.WithoutProxies(env)
	if provider == "claude" || provider == "pi" || provider == "antigravity" {
		return confighome.WriteJSON(root, "native.env.private.json", persisted)
	}
	return tool.WriteJSON(filepath.Join(root, "native.env.private.json"), persisted)
}

// CopyNativeConfig copies connection and model-routing configuration into the
// visible config directory. Authentication files stay in privateDestination so
// an execution overlay can link them for one record run without retaining them.
// The source is discovered from the standard environment or HOME location;
// callers cannot inject an arbitrary configuration path. Generated catalog
// references name publishedDestination even when destination is still staging.
func CopyNativeConfig(provider, destination, publishedDestination, privateDestination string, env map[string]string) error {
	for _, name := range recordingProxyEnvironmentNames {
		delete(env, name)
	}
	if provider == "pi" {
		if err := os.MkdirAll(destination, 0o700); err != nil {
			return err
		}
		maps.Copy(env, confighome.Select(piconfig.EnvironmentNames(), os.LookupEnv))
		return piconfig.Import(privateDestination)
	}
	if provider == "antigravity" {
		maps.Copy(env, confighome.Select(antigravityconfig.EnvironmentNames(), os.LookupEnv))
		return os.MkdirAll(destination, 0o700)
	}
	if provider != "codex" && provider != "claude" {
		return errors.New("unsupported provider")
	}
	if provider == "claude" {
		source, err := claudeconfig.Source()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(destination, 0o700); err != nil {
			return err
		}
		parent := confighome.Select(claudeconfig.EnvironmentNames(), os.LookupEnv)
		targets := claudeconfig.Targets{Config: destination, Private: privateDestination}
		selected, err := claudeconfig.Import(source, targets, parent, claudeconfig.SettingsFirst)
		if err != nil {
			return err
		}
		maps.Copy(env, selected)
		return nil
	}
	for _, key := range nativeEnvironmentNames(provider) {
		if IsRecordingProxyEnvironmentName(key) {
			continue
		}
		if value, ok := os.LookupEnv(key); ok {
			env[key] = value
		}
	}
	name, fallback := "CODEX_HOME", ".codex"
	source, found := os.LookupEnv(name)
	if found {
		if !filepath.IsAbs(source) {
			return fmt.Errorf("%s must be an absolute path", name)
		}
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		source = filepath.Join(home, fallback)
	}
	info, err := os.Lstat(source)
	if os.IsNotExist(err) {
		return os.MkdirAll(destination, 0o700)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("native configuration source is not an unlinked directory: %s", source)
	}
	if err := os.MkdirAll(destination, 0o700); err != nil {
		return err
	}
	configFile, authFile := "config.toml", "auth.json"
	configSource := filepath.Join(source, configFile)
	from := configSource
	info, err = os.Lstat(from)
	if os.IsNotExist(err) {
		info = nil
	} else if err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("native configuration file is not regular: %s", from)
	}
	if info != nil {
		if err := tool.CopyFile(from, filepath.Join(destination, configFile)); err != nil {
			return err
		}
	}
	from = filepath.Join(source, authFile)
	info, err = os.Lstat(from)
	if os.IsNotExist(err) {
		info = nil
	} else if err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("native authentication file is not regular: %s", from)
	}
	if info != nil {
		if err := tool.CopyFile(from, filepath.Join(privateDestination, authFile)); err != nil {
			return err
		}
	}
	if err := codexAuthEnvironment(filepath.Join(destination, "config.toml"), env); err != nil {
		return err
	}
	if err := filterCodexConfig(filepath.Join(destination, "config.toml")); err != nil {
		return err
	}
	return copyCodexModelCatalog(configSource, filepath.Join(destination, "config.toml"), filepath.Join(publishedDestination, "model-catalog.json"))
}

func nativeEnvironmentNames(provider string) []string {
	names := append(RecordingProxyEnvironmentNames(), "SSL_CERT_FILE", "SSL_CERT_DIR")
	switch provider {
	case "codex":
		names = append(names,
			"OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_API_KEY",
		)
	case "antigravity":
		return append(RecordingProxyEnvironmentNames(), antigravityconfig.EnvironmentNames()...)
	case "pi":
		return append(RecordingProxyEnvironmentNames(), piconfig.EnvironmentNames()...)
	case "claude":
		return append(RecordingProxyEnvironmentNames(), claudeconfig.EnvironmentNames()...)
	}
	return names
}

var recordingProxyEnvironmentNames = confighome.ProxyNames()

// RecordingProxyEnvironmentNames returns the proxy variables forwarded to
// official recordings by name. Ambient values are read at execution time and
// are never persisted; explicitly selected configuration is handled separately.
func RecordingProxyEnvironmentNames() []string {
	return confighome.ProxyNames()
}

// IsRecordingProxyEnvironmentName reports whether name is an ambient proxy
// variable forwarded to official recordings.
func IsRecordingProxyEnvironmentName(name string) bool {
	return confighome.IsProxy(name)
}

func copyCodexModelCatalog(sourceConfig, destinationConfig, publishedCatalog string) error {
	var source struct {
		Catalog string `toml:"model_catalog_json"`
	}
	data, err := os.ReadFile(sourceConfig)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := toml.Unmarshal(data, &source); err != nil {
		return err
	}
	if source.Catalog == "" {
		return nil
	}
	catalog := source.Catalog
	if !filepath.IsAbs(catalog) {
		catalog = filepath.Join(filepath.Dir(sourceConfig), catalog)
	}
	info, err := os.Lstat(catalog)
	if err != nil {
		return fmt.Errorf("codex model catalog: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("codex model catalog is not a regular file: %s", catalog)
	}
	target := filepath.Join(filepath.Dir(destinationConfig), "model-catalog.json")
	if err := tool.CopyFile(catalog, target); err != nil {
		return err
	}
	var destination tool.Object
	data, err = os.ReadFile(destinationConfig)
	if err != nil {
		return err
	}
	if err := toml.Unmarshal(data, &destination); err != nil {
		return err
	}
	destination["model_catalog_json"] = publishedCatalog
	data, err = toml.Marshal(destination)
	if err != nil {
		return err
	}
	return os.WriteFile(destinationConfig, data, 0o600)
}

func scrubNative(root string) error {
	var errs []error
	for _, name := range []string{"native.env.private.json", "config/auth.json", "config/.credentials.json", "config/config.toml", "config/settings.json"} {
		if err := os.Remove(filepath.Join(root, name)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// StdinEOFAction permits the bounded failure case to signal only after
// the official main driver has consumed the terminal idle and closed input.
func StdinEOFAction(provider string, plan tool.Object, officialMain bool) string {
	if provider == "claude" && (plan["driverProfile"] == "interrupt" ||
		(officialMain && plan["caseId"] == "SDK-CASE-065" && plan["driverProfile"] == "execution-failure")) {
		return "interrupt"
	}
	return "close"
}

func prepareModelFailureOptions(o *Options, plan tool.Object) error {
	if o.Config != "" || o.InitialModel != "" || (o.Model != "" && o.Model != corpus.ModelFailureModel) ||
		plan["model"] != corpus.ModelFailureModel || !slices.Equal(tool.Strings(plan["prompts"]), []string{corpus.ModelFailurePrompt}) {
		return errors.New("loopback failure requires the fixed model and input without external configuration")
	}
	args := []string{"app-server"}
	if plan["provider"] == "pi" {
		args = []string{"--mode", "rpc"}
	}
	if !slices.Equal(tool.Strings(plan["args"]), args) {
		return errors.New("loopback failure requires the default native protocol arguments")
	}
	for _, key := range []string{"HOME", "TMPDIR", "PATH"} {
		if o.RuntimeEnv[key] == "" {
			return errors.New("loopback failure requires an isolated runtime environment")
		}
	}
	return nil
}
