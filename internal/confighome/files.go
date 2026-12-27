package confighome

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func Prepare(prefix string, populate func(string) error) (string, error) {
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		return "", err
	}
	if err := populate(dir); err != nil {
		return "", errors.Join(err, os.RemoveAll(dir))
	}
	return dir, nil
}

func Source(override, fallback string) (string, error) {
	if dir, found := os.LookupEnv(override); found {
		if !filepath.IsAbs(dir) {
			return "", fmt.Errorf("%s must be an absolute path", override)
		}
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("user home must be an absolute path")
	}
	return filepath.Join(home, fallback), nil
}

func OpenSource(dir string) (*os.Root, error) {
	root, err := openDirectory(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return root, err
}

func openDirectory(dir string) (*os.Root, error) {
	if dir == "" {
		return nil, errors.New("missing configuration directory")
	}
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("configuration path is not an unlinked directory: %s", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.Join(fmt.Errorf("configuration directory changed while opening: %s", dir), err, root.Close())
	}
	return root, nil
}

func ReadOptional(root *os.Root, name string) ([]byte, error) {
	return readOptional(root, name, false)
}

func readOptional(root *os.Root, name string, private bool) ([]byte, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || (private && info.Mode().Perm()&0o077 != 0) {
		return nil, fmt.Errorf("configuration file must be a regular file with the required permissions: %s", name)
	}
	file, err := openRead(root, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) || !opened.Mode().IsRegular() || (private && opened.Mode().Perm()&0o077 != 0) {
		return nil, fmt.Errorf("configuration file changed while opening: %s", name)
	}
	return io.ReadAll(file)
}

func ReadPrivateJSON(dir, name string, value any) error {
	if dir == "" {
		return nil
	}
	root, err := OpenSource(dir)
	if err != nil || root == nil {
		return err
	}
	defer root.Close()
	data, err := readOptional(root, name, true)
	if err != nil || data == nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func WriteJSON(dir, name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(dir, name, append(data, '\n'))
}

func WriteFile(dir, name string, data []byte) error {
	if name == "." || name != filepath.Base(name) || !filepath.IsLocal(name) {
		return fmt.Errorf("invalid configuration filename: %q", name)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := openDirectory(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}
