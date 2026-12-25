package piconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/zoumo/agent-sdk-go/internal/confighome"
)

const ConfigEnv = "PI_CODING_AGENT_DIR"

var privateFiles = []string{"auth.json", "models.json"}

var environmentNames = []string{
	"SSL_CERT_FILE", "SSL_CERT_DIR",
	"OPENAI_API_KEY", "OPENAI_BASE_URL", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY",
}

func PrivateFiles() []string { return slices.Clone(privateFiles) }

func EnvironmentNames() []string { return slices.Clone(environmentNames) }

func IsEnvironmentName(name string) bool { return slices.Contains(environmentNames, name) }

func Import(destination string) error {
	root, err := openConfig()
	if err != nil || root == nil {
		return err
	}
	defer root.Close()

	for _, name := range privateFiles {
		data, err := confighome.ReadOptional(root, name)
		if err != nil {
			return err
		}
		if data != nil {
			if err := confighome.WriteFile(destination, name, data); err != nil {
				return err
			}
		}
	}
	return nil
}

func openConfig() (*os.Root, error) {
	if dir, explicit := os.LookupEnv(ConfigEnv); explicit {
		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("%s must be an absolute path", ConfigEnv)
		}
		return confighome.OpenSource(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(home) {
		return nil, errors.New("user home must be an absolute path")
	}
	path := filepath.Join(home, ".pi")
	parent, err := confighome.OpenSource(path)
	if err != nil || parent == nil {
		return nil, err
	}
	defer parent.Close()

	info, err := parent.Lstat("agent")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("configuration path is not an unlinked directory: %s", filepath.Join(path, "agent"))
	}
	root, err := parent.OpenRoot("agent")
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.Join(errors.New("configuration directory changed while opening"), err, root.Close())
	}
	return root, nil
}
