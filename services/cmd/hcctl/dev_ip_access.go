package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jonluo94/deepseek-harness-cloud/services/internal/access"
	"github.com/jonluo94/deepseek-harness-cloud/services/internal/config"
)

// Add an IP alias without changing the OIDC issuer, identities, runtime
// authorities, storage manifests, or credentials of existing workspaces.
func initLocalIPAccess() error {
	invalid := errors.New("IP access initialization requires HC_PUBLIC_IP, a valid local access configuration")
	root, err := filepath.Abs(".local")
	if err != nil {
		return invalid
	}
	path := filepath.Join(root, "access-config.json")
	o, err := access.LoadOptions(path)
	if err != nil || o.Environment != "local" {
		return invalid
	}
	if value := os.Getenv("HC_IP_ONLY"); value != "" {
		o.IPOnly, err = strconv.ParseBool(value)
		if err != nil {
			return invalid
		}
	}
	ip := net.ParseIP(os.Getenv("HC_PUBLIC_IP"))
	if ip == nil {
		return invalid
	}
	port := func(name string, fallback int) int {
		if value := os.Getenv(name); value != "" {
			n, err := strconv.Atoi(value)
			if err != nil {
				return 0
			}
			return n
		}
		return fallback
	}
	scheme := os.Getenv("HC_IP_SCHEME")
	if scheme == "" && o.IPAccess != nil {
		scheme = o.IPAccess.Scheme
	}
	opts := &access.IPOptions{Address: ip.String(), PortalPort: port("HC_IP_PORTAL_PORT", 42013), Scheme: scheme, PortalUpstream: "http://127.0.0.1:42013"}
	if scheme != "http" {
		opts.PortalUpstream = "https://127.0.0.1:42013"
		opts.UpstreamCAFile = filepath.Join(root, "auth/cert.pem")
		opts.CertificateFile = filepath.Join(root, "ip-access/cert.pem")
		opts.KeyFile = filepath.Join(root, "ip-access/key.pem")
	}
	if opts.Validate() != nil || scheme == "http" && !o.IPOnly {
		return invalid
	}
	if scheme != "http" {
		if err := issueIPCertificate(root, opts); err != nil {
			return err
		}
	}
	o.IPAccess = opts
	raw, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return invalid
	}
	return writeIPFile(path, raw)
}

func issueIPCertificate(root string, opts *access.IPOptions) error {
	invalid := errors.New("IP access certificate generation failed")
	caPEM, err := config.ReadPrivateFile(opts.UpstreamCAFile)
	if err != nil {
		return invalid
	}
	caBlock, _ := pem.Decode(caPEM)
	if caBlock == nil {
		return invalid
	}
	ca, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil || !ca.IsCA {
		return invalid
	}
	keyPEM, err := config.ReadPrivateFile(filepath.Join(root, "auth/key.pem"))
	if err != nil {
		return invalid
	}
	defer clear(keyPEM)
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		return invalid
	}
	signer, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return invalid
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return invalid
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return invalid
	}
	leaf := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Harness Cloud IP Access"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0), IPAddresses: []net.IP{net.ParseIP(opts.Address)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ca.NotAfter.Before(leaf.NotAfter) {
		leaf.NotAfter = ca.NotAfter
	}
	cert, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, signer)
	if err != nil {
		return invalid
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return invalid
	}
	defer clear(private)
	if err = os.MkdirAll(filepath.Dir(opts.KeyFile), 0700); err != nil {
		return invalid
	}
	if err = writeIPFile(opts.CertificateFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})); err != nil {
		return err
	}
	if err = writeIPFile(opts.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})); err != nil {
		return err
	}
	return nil
}

func writeIPFile(path string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ip-access-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return nil
}
