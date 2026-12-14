//go:build !darwin

package secrets

import "errors"

type platformBackend struct{}

func (platformBackend) Save(_, _, _ string) error {
	return errors.New("当前系统不支持 macOS 钥匙串，请改用 $ENV_VAR 环境变量引用凭据")
}

func (platformBackend) Load(_, _ string) (string, error) {
	return "", errors.New("当前系统不支持 macOS 钥匙串，请改用 $ENV_VAR 环境变量引用凭据")
}

func (platformBackend) Delete(_, _ string) error {
	return nil
}
