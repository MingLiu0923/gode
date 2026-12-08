//go:build !darwin

package ai

import "errors"

func saveKeychainSecret(_, _ string) error {
	return errors.New("当前系统不支持 macOS 钥匙串，请改用 $ENV_VAR 环境变量引用 API Key")
}

func loadKeychainSecret(_ string) (string, error) {
	return "", errors.New("当前系统不支持 macOS 钥匙串，请改用 $ENV_VAR 环境变量引用 API Key")
}

func deleteKeychainSecret(_ string) error {
	return nil
}
