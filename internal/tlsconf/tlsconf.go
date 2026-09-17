// Package tlsconf 负责 FTPS 的 TLS 证书与 SFTP 的 SSH 主机密钥：
// 未提供时全自动生成，主机密钥持久化以保证客户端指纹稳定。
package tlsconf

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/ssh"
)

// LoadCert 返回 FTPS 使用的 tls.Config。
// certFile 与 keyFile 均为空时，生成仅在内存中存活的自签证书（不落盘）。
func LoadCert(certFile, keyFile string) (*tls.Config, error) {
	var cert tls.Certificate
	var err error

	if certFile == "" && keyFile == "" {
		cert, err = selfSigned()
		if err != nil {
			return nil, fmt.Errorf("生成自签证书失败: %w", err)
		}
	} else {
		cert, err = tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("加载证书 %s / %s 失败: %w", certFile, keyFile, err)
		}
	}

	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}, nil
}

// selfSigned 生成 ECDSA P-256 自签证书，覆盖 localhost 与回环地址。
func selfSigned() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "ftps-server 自签证书"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.IPv6loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  key,
	}, nil
}

// hostKeyFileName 是默认持久化的主机密钥文件名。
const hostKeyFileName = "hostkey"

// DefaultDir 返回主机密钥的默认存放目录（用户配置目录下的 ftps-server）。
func DefaultDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ".ftps-server"
	}
	return filepath.Join(base, "ftps-server")
}

// LoadHostKey 使用默认目录加载主机密钥，main 装配用。
func LoadHostKey(explicitPath string) (ssh.Signer, error) {
	return LoadHostKeyIn(DefaultDir(), explicitPath)
}
