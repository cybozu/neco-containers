package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"log/slog"
	"math/big"
	"testing"
	"time"

	"github.com/Hsn723/certspotter-client/api"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
)

func generateCert(t *testing.T) (*x509.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(time.Hour),
	}
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	return mustParseCert(t, certDER), base64.StdEncoding.EncodeToString(pemBytes)
}

func mustParseCert(t *testing.T, der []byte) *x509.Certificate {
	t.Helper()
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func certFingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

func makeCertificateRequest(namespace, name, issuerName string, certBase64 string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "cert-manager.io",
		Version: "v1",
		Kind:    "CertificateRequest",
	})
	obj.SetNamespace(namespace)
	obj.SetName(name)
	_ = unstructured.SetNestedField(obj.Object, issuerName, "spec", "issuerRef", "name")
	_ = unstructured.SetNestedField(obj.Object, targetKind, "spec", "issuerRef", "kind")
	if certBase64 != "" {
		_ = unstructured.SetNestedField(obj.Object, certBase64, "status", "certificate")
	}
	return obj
}

func newTestFilter(t *testing.T, objs ...runtime.Object) *inclusterFilter {
	t.Helper()
	scheme := runtime.NewScheme()
	client := fake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{
			certificateRequestGVR: "CertificateRequestList",
		},
		objs...,
	)
	return &inclusterFilter{
		client: client,
		logger: slog.New(slog.DiscardHandler),
	}
}

func TestClusterCerts_Empty(t *testing.T) {
	t.Parallel()
	f := newTestFilter(t)
	known, err := f.clusterCerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(known.certSHA256) != 0 {
		t.Errorf("expected empty fingerprints, got %d", len(known.certSHA256))
	}
}

func TestClusterCerts_ValidCert(t *testing.T) {
	t.Parallel()
	cert, certBase64 := generateCert(t)
	expected := certFingerprint(cert)

	f := newTestFilter(t,
		makeCertificateRequest("default", "cr-1", "clouddns", certBase64),
	)
	known, err := f.clusterCerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := known.certSHA256[expected]; !ok {
		t.Errorf("expected fingerprint %s not found", expected)
	}
}

func TestClusterCerts_MultipleIssuers(t *testing.T) {
	t.Parallel()
	cert1, certBase64_1 := generateCert(t)
	cert2, certBase64_2 := generateCert(t)

	f := newTestFilter(t,
		makeCertificateRequest("ns1", "cr-1", "clouddns", certBase64_1),
		makeCertificateRequest("ns2", "cr-2", "clouddns-letsencrypt", certBase64_2),
	)
	known, err := f.clusterCerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := known.certSHA256[certFingerprint(cert1)]; !ok {
		t.Error("clouddns cert fingerprint not found")
	}
	if _, ok := known.certSHA256[certFingerprint(cert2)]; !ok {
		t.Error("clouddns-letsencrypt cert fingerprint not found")
	}
}

func TestClusterCerts_NoCertificate(t *testing.T) {
	t.Parallel()
	f := newTestFilter(t,
		makeCertificateRequest("default", "cr-1", "clouddns", ""),
	)
	known, err := f.clusterCerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(known.certSHA256) != 0 {
		t.Errorf("expected empty fingerprints for pending CR, got %d", len(known.certSHA256))
	}
}

func TestClusterCerts_InvalidBase64(t *testing.T) {
	t.Parallel()
	cr := makeCertificateRequest("default", "cr-1", "clouddns", "not-valid-base64!!!")
	f := newTestFilter(t, cr)
	known, err := f.clusterCerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(known.certSHA256) != 0 {
		t.Errorf("expected invalid base64 to be skipped, got %d fingerprints", len(known.certSHA256))
	}
}

func TestFilter_RemovesKnownIssuances(t *testing.T) {
	t.Parallel()
	cert, certBase64 := generateCert(t)
	fp := certFingerprint(cert)

	f := newTestFilter(t,
		makeCertificateRequest("default", "cr-1", "clouddns", certBase64),
	)
	issuances := []api.Issuance{
		{CertSHA256: fp},
		{CertSHA256: "unknown-fingerprint"},
	}
	result, err := f.Filter(issuances)
	if err != nil {
		t.Fatal(err)
	}
	if len(result) != 1 {
		t.Fatalf("expected 1 issuance, got %d", len(result))
	}
	if result[0].CertSHA256 != "unknown-fingerprint" {
		t.Errorf("expected unknown-fingerprint to remain, got %s", result[0].CertSHA256)
	}
}

func TestFilter_PassesAllWhenNoClusterCerts(t *testing.T) {
	t.Parallel()
	f := newTestFilter(t)
	issuances := []api.Issuance{
		{CertSHA256: "fp-1"},
		{CertSHA256: "fp-2"},
	}
	result, err := f.Filter(issuances)
	if err != nil {
		t.Fatal(err)
	}
	if len(result) != 2 {
		t.Errorf("expected 2 issuances, got %d", len(result))
	}
}

func TestFilter_RemovesAllWhenAllKnown(t *testing.T) {
	t.Parallel()
	cert, certBase64 := generateCert(t)

	f := newTestFilter(t,
		makeCertificateRequest("default", "cr-1", "clouddns", certBase64),
	)
	issuances := []api.Issuance{
		{CertSHA256: certFingerprint(cert)},
	}
	result, err := f.Filter(issuances)
	if err != nil {
		t.Fatal(err)
	}
	if len(result) != 0 {
		t.Errorf("expected 0 issuances, got %d", len(result))
	}
}

// testVectorPEM is a certificate containing an SCT list extension
// (1.3.6.1.4.1.11129.2.4.2) generated by openssl.
// testVectorTBSSHA256 was computed independently, with a script whose results
// matched the tbs_sha256 values returned by the Cert Spotter API for
// certificates issued in Neco clusters.
const testVectorPEM = `-----BEGIN CERTIFICATE-----
MIIDCzCCAfOgAwIBAgIULHKXjdBmr/1St4/tu/U/I/y4XM0wDQYJKoZIhvcNAQEL
BQAwDDEKMAgGA1UEAwwBdDAeFw0yNjEyMDgwMzE5MjFaFw0yNjEyMDkwMzE5MjFa
MAwxCjAIBgNVBAMMAXQwggEiMA0GCSqGSIb3DQEBAQUAA4IBDwAwggEKAoIBAQCX
Uifp9QM1o6JXiirDh512Dqp+956xPzQmBCgshvuE1rWKtEhahAGJO7T0osuhbo01
+tp6A+t6laAvn/VcY8p6Fu93L8/f8YyZuUS7VCL7nVIM5mS70BBAvxe+RqCIlMp5
GFqkagb/UU/k4wvLFDg9ZbmLzDN2SlFqkIBncqSxUgtp/rsAUU0ItLlnDggSlZHK
Ef9FZR/O7I+uUG/hc6iDAukcLTke3I273Bc8LeJQJjsTmzhO4+AL4w20M8vLfFPg
e0QQqiiq+fOXKZqepgvItpwU1qY0ZkaoanFRcKydV89uW1PqlFRbcyl9Vwu0ZcOZ
Jr3Y6XUn3gBP3b15vZBZAgMBAAGjZTBjMB0GA1UdDgQWBBTIOHBz53bCbCV6unXK
MG8oCP8b0DAfBgNVHSMEGDAWgBTIOHBz53bCbCV6unXKMG8oCP8b0DAPBgNVHRMB
Af8EBTADAQH/MBAGCisGAQQB1nkCBAIEAgUAMA0GCSqGSIb3DQEBCwUAA4IBAQAT
ObGTKzK72p0xl64DZXzRAXN80nOnDqy4JA9lmZoDJqLVZHzjYYFWV5JaUrUG1au/
lL9gMVlINbxBR7V1iMaax4/k8pGQBF8LPXN/2r5ZyBUMVZcLKvlEJ79P0fcpuYLu
JOEK6TPFR76qbn0m9ESyc/wSnofM4xqGg4f8As30aVVAkKLKq3O5sxl/eruWp/I+
9j3AkVNouag96K6EUjcjS5Vf+I59pcgyye4LnCNnaCNr9j++9Uf3uMvmAxRrEXTz
Mq5YC/rgCO7YwjgfirDA83gCLFK5XTW/OA+SUSL8uZVtmoEwPWB7N/SZgs6PyFBL
g8krBxvBLDbfFKsgGI81
-----END CERTIFICATE-----
`

const testVectorTBSSHA256 = "589a608a8ac5edc80cfa1bb3af5db147af0acbf8c34440245d74d1d3f4a136a4"

// generatePrecertAndFinal returns a precertificate and the corresponding final
// certificate. They share the same TBSCertificate except that the precertificate
// has the poison extension and the final certificate has the SCT list extension.
func generatePrecertAndFinal(t *testing.T) (precert, final *x509.Certificate, finalBase64 string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	newTemplate := func(ext pkix.Extension) *x509.Certificate {
		return &x509.Certificate{
			SerialNumber:    big.NewInt(42),
			Subject:         pkix.Name{CommonName: "example.com"},
			DNSNames:        []string{"example.com"},
			NotBefore:       now,
			NotAfter:        now.Add(time.Hour),
			ExtraExtensions: []pkix.Extension{ext},
		}
	}
	poison := pkix.Extension{Id: oidPrecertPoison, Critical: true, Value: asn1.NullBytes}
	scts := pkix.Extension{Id: oidSCTList, Value: []byte{0x04, 0x03, 0x01, 0x02, 0x03}}

	precertDER, err := x509.CreateCertificate(rand.Reader, newTemplate(poison), newTemplate(poison), &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	finalDER, err := x509.CreateCertificate(rand.Reader, newTemplate(scts), newTemplate(scts), &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: finalDER})
	return mustParseCert(t, precertDER), mustParseCert(t, finalDER), base64.StdEncoding.EncodeToString(pemBytes)
}

func mustTBSSHA256(t *testing.T, cert *x509.Certificate) string {
	t.Helper()
	h, err := tbsSHA256(cert)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestTBSSHA256_TestVector(t *testing.T) {
	t.Parallel()
	block, _ := pem.Decode([]byte(testVectorPEM))
	if block == nil {
		t.Fatal("failed to decode test vector")
	}
	cert := mustParseCert(t, block.Bytes)
	if got := mustTBSSHA256(t, cert); got != testVectorTBSSHA256 {
		t.Errorf("expected %s, got %s", testVectorTBSSHA256, got)
	}
}

func TestTBSSHA256_PrecertMatchesFinal(t *testing.T) {
	t.Parallel()
	precert, final, _ := generatePrecertAndFinal(t)
	if certFingerprint(precert) == certFingerprint(final) {
		t.Fatal("precert and final cert must have different SHA-256")
	}
	if p, f := mustTBSSHA256(t, precert), mustTBSSHA256(t, final); p != f {
		t.Errorf("expected precert and final cert to share TBS hash, got %s and %s", p, f)
	}

	other, _ := generateCert(t)
	if mustTBSSHA256(t, other) == mustTBSSHA256(t, final) {
		t.Error("expected different certificates to have different TBS hashes")
	}
}

func TestTBSSHA256_NoExcludedExtensions(t *testing.T) {
	t.Parallel()
	cert, _ := generateCert(t)
	sum := sha256.Sum256(cert.RawTBSCertificate)
	if got, want := mustTBSSHA256(t, cert), hex.EncodeToString(sum[:]); got != want {
		t.Errorf("expected TBS hash to be the digest of the unmodified TBSCertificate %s, got %s", want, got)
	}
}

func TestClusterCerts_TBSHash(t *testing.T) {
	t.Parallel()
	_, final, finalBase64 := generatePrecertAndFinal(t)

	f := newTestFilter(t,
		makeCertificateRequest("default", "cr-1", "clouddns", finalBase64),
	)
	known, err := f.clusterCerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := known.tbsSHA256[mustTBSSHA256(t, final)]; !ok {
		t.Error("expected TBS hash not found")
	}
}

func TestFilter_RemovesPrecertIssuances(t *testing.T) {
	t.Parallel()
	precert, _, finalBase64 := generatePrecertAndFinal(t)

	f := newTestFilter(t,
		makeCertificateRequest("default", "cr-1", "clouddns", finalBase64),
	)
	// Cert Spotter returns the precertificate's digest in cert_sha256 while
	// only the precertificate is logged.
	issuances := []api.Issuance{
		{CertSHA256: certFingerprint(precert), TBSSHA256: mustTBSSHA256(t, precert)},
		{CertSHA256: "unknown-fingerprint", TBSSHA256: "unknown-tbs"},
	}
	result, err := f.Filter(issuances)
	if err != nil {
		t.Fatal(err)
	}
	if len(result) != 1 {
		t.Fatalf("expected 1 issuance, got %d", len(result))
	}
	if result[0].CertSHA256 != "unknown-fingerprint" {
		t.Errorf("expected unknown-fingerprint to remain, got %s", result[0].CertSHA256)
	}
}
