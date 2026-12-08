//go:build darwin

package ai

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

func saveKeychainSecret(account, secret string) error {
	cmd := exec.Command("/usr/bin/security",
		"add-generic-password",
		"-U",
		"-s", keychainServiceName,
		"-a", account,
		"-w", secret,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("保存到 macOS 钥匙串失败: %s", msg)
	}
	return nil
}

func loadKeychainSecret(account string) (string, error) {
	cmd := exec.Command("/usr/bin/security",
		"find-generic-password",
		"-s", keychainServiceName,
		"-a", account,
		"-w",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", errors.New("钥匙串中未找到对应 API Key")
	}
	return strings.TrimSpace(stdout.String()), nil
}

func deleteKeychainSecret(account string) error {
	cmd := exec.Command("/usr/bin/security",
		"delete-generic-password",
		"-s", keychainServiceName,
		"-a", account,
	)
	_ = cmd.Run()
	return nil
}
