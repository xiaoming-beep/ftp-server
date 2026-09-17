package tlsconf

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/ssh"
)

// LoadHostKeyIn 加载 SSH 主机密钥签名器。
// explicitPath 非空时使用该文件（不存在则生成到该路径）；否则使用 dir/hostkey。
// 生成的密钥持久化，保证重启后客户端看到的主机指纹不变。
func LoadHostKeyIn(dir, explicitPath string) (ssh.Signer, error) {
	path := explicitPath
	if path == "" {
		path = filepath.Join(dir, hostKeyFileName)
	}

	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		signer, perr := ssh.ParsePrivateKey(data)
		if perr != nil {
			return nil, fmt.Errorf("解析主机密钥 %s 失败: %w", path, perr)
		}
		return signer, nil
	case os.IsNotExist(err):
		return generateHostKey(path)
	default:
		return nil, fmt.Errorf("读取主机密钥 %s 失败: %w", path, err)
	}
}

// generateHostKey 生成新的 ED25519 主机密钥并写入 path（0600）。
func generateHostKey(path string) (ssh.Signer, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("生成主机密钥失败: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "ftps-server 主机密钥")
	if err != nil {
		return nil, fmt.Errorf("编码主机密钥失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("创建密钥目录 %s 失败: %w", filepath.Dir(path), err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("写入主机密钥 %s 失败: %w", path, err)
	}
	defer f.Close()
	if err := pem.Encode(f, block); err != nil {
		return nil, fmt.Errorf("写入主机密钥 %s 失败: %w", path, err)
	}

	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("加载新主机密钥失败: %w", err)
	}
	return signer, nil
}

// Fingerprint 返回密钥的 SHA256 指纹（日志展示用）。
func Fingerprint(signer ssh.Signer) string {
	return ssh.FingerprintSHA256(signer.PublicKey())
}
