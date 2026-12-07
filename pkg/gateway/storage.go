package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"go.mau.fi/mautrix-telegram/pkg/gotd/session"
)

// sessionFile 原子替换授权文件，防止进程在写入期间退出导致已绑定账号无法恢复。
type sessionFile string

func (f sessionFile) LoadSession(_ context.Context) ([]byte, error) {
	data, err := os.ReadFile(string(f))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, session.ErrNotFound
	}
	return data, err
}

func (f sessionFile) StoreSession(_ context.Context, data []byte) error {
	return writePrivateFile(string(f), data)
}

func writePrivateFile(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".telegram-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func (a *account) saveProfile(profile Profile) error {
	data, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	return writePrivateFile(filepath.Join(a.dir, "profile.json"), data)
}
