package lifecycle_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/zoumo/agent-sdk-go/internal/replay/tool"
	. "github.com/zoumo/agent-sdk-go/replay/internal/lifecycle"
	"github.com/zoumo/agent-sdk-go/replay/internal/protocol/recording"
)

const (
	recordTargetFile = "record-target.private"
)

var routeEnvironmentEntries = []string{"workspace", "home", "config", "tmp", "history-seed"}

type testLock struct {
	file *os.File
}

func (l *testLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := errors.Join(syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN), l.file.Close())
	l.file = nil
	return err
}

func actionLock(fixtureDir string, exclusive bool) (*testLock, error) {
	f, err := os.OpenFile(filepath.Join(fixtureDir, "locks", "action.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("%w: wait for all clients and peers to close", ErrBusy)
		}
		return nil, err
	}
	return &testLock{file: f}, nil
}

func bindRouteSlots(routeRoot, targetRoot string) error {
	info, err := os.Lstat(targetRoot)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("route target is not an unlinked directory: %s", targetRoot)
	}
	if err := os.MkdirAll(routeRoot, 0o700); err != nil {
		return err
	}
	for _, name := range routeEnvironmentEntries {
		target := filepath.Join(targetRoot, name)
		info, err := os.Lstat(target)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("route entry is not an unlinked directory: %s", target)
		}
		temp, err := os.MkdirTemp(routeRoot, "."+name+"-")
		if err != nil {
			return err
		}
		if err := os.Remove(temp); err != nil {
			return err
		}
		if err := os.Symlink(target, temp); err != nil {
			return err
		}
		if err := os.Rename(temp, filepath.Join(routeRoot, name)); err != nil {
			_ = os.Remove(temp)
			return err
		}
	}
	return nil
}

func readIndex(path string) (*Index, error) {
	var index Index
	if err := tool.ReadJSON(path, &index); err != nil {
		return nil, err
	}
	fixtureDir, err := CanonicalFixtureDir(filepath.Dir(filepath.Dir(path)))
	if err != nil {
		return nil, err
	}
	var materials MaterialIndex
	if err := tool.ReadJSON(MaterialIndexPath(fixtureDir), &materials); err != nil {
		return nil, err
	}
	for i := range materials.Materials {
		materials.Materials[i].Path = MaterialRoot(fixtureDir, materials.Materials[i].ID)
	}
	index.Artifacts = materials.Materials
	return &index, nil
}

func connectionRecordingPath(material, connection string) (string, error) {
	switch connection {
	case "main":
		return filepath.Join(material, "raw", "raw.jsonl"), nil
	case "probe":
		return filepath.Join(material, "remote-probe", "raw", "raw.jsonl"), nil
	default:
		return "", fmt.Errorf("connection %s has no recording phase", connection)
	}
}

func recordingFrameCount(path, provider string) (int, error) {
	source, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	document, readErr := recording.Read(source, provider, recording.Limits{})
	return len(document.Frames), errors.Join(readErr, source.Close())
}
