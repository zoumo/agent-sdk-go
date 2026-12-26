package antigravity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
)

var _ agent.ModelLister = (*Core)(nil)

func (c *Core) ListModels(ctx context.Context, options agent.ListModelsOptions) (agent.ModelCatalog, error) {
	return modelcatalog.List(ctx, &c.models, c.leases, options, func(ctx context.Context, _ struct{}) (agent.ModelCatalog, error) {
		catalog, err := c.probeModels(ctx)
		if ctx.Err() != nil {
			return agent.ModelCatalog{}, ctx.Err()
		}
		if err != nil {
			if typed, ok := errors.AsType[*agent.Error](err); ok && typed.Reason == agent.ErrorReasonListModelsUnsupported {
				return agent.ModelCatalog{}, err
			}
			return agent.ModelCatalog{}, modelcatalog.Unavailable(err)
		}
		return catalog, nil
	})
}

func (c *Core) probeModels(ctx context.Context) (catalog agent.ModelCatalog, err error) {
	root, err := os.MkdirTemp("", "agent-sdk-agy-models-")
	if err != nil {
		return catalog, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()

	args, err := stageProbeArgs(c.config.Launch.Args, c.config.Launch.Dir, root)
	if err != nil {
		return catalog, err
	}
	cwd := filepath.Join(root, "workspace")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		return catalog, err
	}
	environment, err := c.config.Launch.Env.ResolveForDir(cwd)
	if err != nil {
		return catalog, err
	}
	home, _ := environment.LookupEnv("HOME")
	profile, _ := environment.LookupEnv("USERPROFILE")
	source := c.config.GeminiDir
	if source == "" {
		if userHome := cmp.Or(home, profile); filepath.IsAbs(userHome) {
			source = filepath.Join(userHome, ".gemini")
		}
	} else if !filepath.IsAbs(source) && c.config.Launch.Dir != "" {
		source = filepath.Join(c.config.Launch.Dir, source)
	}
	geminiDir := filepath.Join(root, "gemini")
	if err := stageProbeConfig(source, geminiDir); err != nil {
		return catalog, err
	}
	if err := ctx.Err(); err != nil {
		return catalog, err
	}

	client, err := c.launchClient(ctx, native.ProcessOptions{
		ConnectionOptions: native.ConnectionOptions{Limits: c.config.Limits},
		Args:              args,
		Cwd:               cwd,
		Env:               environment.Declaration(),
		GeminiDir:         geminiDir,
		Sandbox:           true,
		DisableTelemetry:  true,
	})
	if err != nil {
		return catalog, err
	}
	stopCancel := context.AfterFunc(ctx, client.BeginClose)
	defer func() {
		stopCancel()
		err = errors.Join(err, client.Close())
	}()
	if _, err := c.initialize(ctx, client); err != nil {
		return catalog, err
	}
	session, err := client.NewSession(ctx, native.SessionOptions{Cwd: cwd})
	if err != nil {
		if rpc, ok := errors.AsType[*native.RPCError](err); ok && rpc.Code == -32601 {
			return catalog, modelcatalog.Unsupported(err)
		}
		return catalog, err
	}
	return projectModelCatalog(session)
}

func stageProbeArgs(args []string, launchDir, root string) ([]string, error) {
	staged := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			return nil, errors.New("antigravity model probe cannot append isolation flags after a launch argument terminator")
		}
		if !strings.HasPrefix(arg, "-") {
			staged = append(staged, arg)
			continue
		}
		option, value, inline := strings.Cut(arg, "=")
		switch strings.ReplaceAll(strings.TrimLeft(option, "-"), "_", "-") {
		case "gemini-dir", "app-data-dir":
			return nil, errors.New("antigravity model probe cannot isolate a native storage flag in launch args")
		case "settings":
			if !inline && index+1 < len(args) {
				index++
				value = args[index]
			}
			if value == "" || strings.HasPrefix(value, "-") {
				return nil, errors.New("antigravity model probe requires a settings path")
			}
			if !filepath.IsAbs(value) && launchDir != "" {
				value = filepath.Join(launchDir, value)
			}
			target := filepath.Join(root, fmt.Sprintf("settings-%d.json", index))
			if err := copyProbeConfig(value, target, false); err != nil {
				return nil, err
			}
			arg = option + "=" + target
		}
		staged = append(staged, arg)
	}
	return staged, nil
}

func stageProbeConfig(source, destination string) error {
	if err := os.Mkdir(destination, 0o700); err != nil {
		return err
	}
	for _, file := range []string{filepath.Join("antigravity-cli", "settings.json"), filepath.Join("config", "config.json")} {
		target := filepath.Join(destination, file)
		if err := os.Mkdir(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if source != "" {
			if err := copyProbeConfig(filepath.Join(source, file), target, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyProbeConfig(source, target string, optional bool) error {
	const maxBytes = 1 << 20
	info, err := os.Stat(source)
	if optional && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return errors.New("antigravity model probe requires a bounded regular configuration file")
	}
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxBytes {
		return errors.New("antigravity model probe configuration exceeds the size limit")
	}
	return os.WriteFile(target, data, 0o600)
}

func projectModelCatalog(session native.SessionResponse) (agent.ModelCatalog, error) {
	if session.Models == nil || session.Models.AvailableModels == nil {
		return agent.ModelCatalog{}, errors.New("antigravity session/new: missing availableModels array")
	}
	current := session.Models.CurrentModelID
	efforts, defaultEffort := currentModelEfforts(current, session.ConfigOptions)
	models := make([]agent.Model, 0, len(session.Models.AvailableModels))
	for _, entry := range session.Models.AvailableModels {
		if strings.TrimSpace(entry.ID) == "" {
			return agent.ModelCatalog{}, errors.New("antigravity session/new: missing native model ID")
		}
		model := agent.Model{
			ID: entry.ID, Name: entry.Name, Description: entry.Description, IsDefault: entry.ID == current,
		}
		if model.IsDefault {
			model.ReasoningEfforts, model.DefaultReasoningEffort = efforts, defaultEffort
		}
		models = append(models, model)
	}
	return agent.ModelCatalog{Models: models}, nil
}

func currentModelEfforts(current string, configs []native.ConfigOption) ([]agent.ReasoningEffort, string) {
	var selectedModel string
	var effort native.ConfigOption
	for _, config := range configs {
		if config.Type != "select" {
			continue
		}
		switch config.Category {
		case "model":
			_ = json.Unmarshal(config.CurrentValue, &selectedModel)
		case "thought_level":
			effort = config
		}
	}
	if current == "" || current != selectedModel {
		return nil, ""
	}
	var options []struct {
		Value       string `json:"value"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(effort.Options, &options); err != nil {
		return nil, ""
	}
	var selectedEffort, defaultEffort string
	_ = json.Unmarshal(effort.CurrentValue, &selectedEffort)
	var efforts []agent.ReasoningEffort
	for _, option := range options {
		if strings.TrimSpace(option.Value) == "" {
			continue
		}
		efforts = append(efforts, agent.ReasoningEffort{ID: option.Value, Description: option.Description})
		if option.Value == selectedEffort {
			defaultEffort = option.Value
		}
	}
	return efforts, defaultEffort
}
