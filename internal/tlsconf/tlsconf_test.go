package tlsconf

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeCertPair 生成一对真实可用的 PEM 证书/私钥文件供测试。
func writeCertPair(t *testing.T, dir string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "测试证书"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	writePEM(t, certPath, "CERTIFICATE", der, 0o644)
	writePEM(t, keyPath, "EC PRIVATE KEY", keyDER, 0o600)
	return certPath, keyPath
}

func writePEM(t *testing.T, path, blockType string, der []byte, perm os.FileMode) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := pem.Encode(f, &pem.Block{Type: blockType, Bytes: der}); err != nil {
		t.Fatal(err)
	}
}

func TestLoadCertSelfSigned(t *testing.T) {
	cfg, err := LoadCert("", "")
	if err != nil {
		t.Fatalf("LoadCert(\"\") = %v", err)
	}
	if len(cfg.Certificates) != 1 {
		t.Fatalf("应有 1 张证书，得到 %d", len(cfg.Certificates))
	}
	cert, err := x509.ParseCertificate(cfg.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if !cert.NotAfter.After(time.Now()) {
		t.Fatal("自签证书应未过期")
	}
	found := false
	for _, ip := range cert.IPAddresses {
		if ip.String() == "127.0.0.1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("SAN 应包含 127.0.0.1: %v", cert.IPAddresses)
	}
}

func TestLoadCertExplicitPair(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := writeCertPair(t, dir)

	cfg, err := LoadCert(certPath, keyPath)
	if err != nil {
		t.Fatalf("LoadCert() = %v", err)
	}
	if len(cfg.Certificates) != 1 {
		t.Fatalf("应有 1 张证书，得到 %d", len(cfg.Certificates))
	}
}

func TestLoadCertMissingFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadCert(filepath.Join(dir, "无.pem"), filepath.Join(dir, "有.key")); err == nil {
		t.Fatal("证书文件不存在应报错")
	}
}

func TestHostKeyGenerateAndPersist(t *testing.T) {
	dir := t.TempDir()

	s1, err := LoadHostKeyIn(dir, "")
	if err != nil {
		t.Fatalf("首次生成 = %v", err)
	}
	if s1.PublicKey().Type() != "ssh-ed25519" {
		t.Fatalf("应为 ED25519 密钥，得到 %s", s1.PublicKey().Type())
	}

	// 第二次加载应读回同一把密钥（客户端指纹稳定）。
	s2, err := LoadHostKeyIn(dir, "")
	if err != nil {
		t.Fatalf("二次加载 = %v", err)
	}
	fp1, fp2 := Fingerprint(s1), Fingerprint(s2)
	if fp1 != fp2 {
		t.Fatalf("两次指纹不同: %s vs %s", fp1, fp2)
	}
}

func TestHostKeyExplicitPathWins(t *testing.T) {
	dir := t.TempDir()
	// 先在 dir 里生成默认密钥，再提供显式密钥，显式应胜出。
	if _, err := LoadHostKeyIn(dir, ""); err != nil {
		t.Fatal(err)
	}
	explicit := filepath.Join(dir, "自定义.key")
	if _, err := LoadHostKeyIn(dir, explicit); err != nil {
		t.Fatalf("显式路径不存在时应自动生成到该路径 = %v", err)
	}
	s, err := LoadHostKeyIn(dir, explicit)
	if err != nil {
		t.Fatal(err)
	}
	if s.PublicKey() == nil {
		t.Fatal("应能加载显式密钥")
	}
}

func TestHostKeyCorruptFile(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "hostkey")
	if err := os.WriteFile(bad, []byte("这不是密钥"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadHostKeyIn(dir, bad); err == nil {
		t.Fatal("损坏的密钥文件应报错")
	}
}

func TestDefaultDir(t *testing.T) {
	if DefaultDir() == "" {
		t.Fatal("默认目录不应为空")
	}
}
