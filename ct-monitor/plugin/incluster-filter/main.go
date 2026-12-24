package main

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"

	"github.com/Hsn723/certspotter-client/api"
	"github.com/Hsn723/ct-monitor/filter"
	"github.com/hashicorp/go-plugin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

const (
	targetKind = "ClusterIssuer"
)

var targetIssuers = []string{
	"clouddns",
	"clouddns-letsencrypt",
}

// Extensions that differ between a precertificate and its final certificate.
// Cert Spotter computes tbs_sha256 with these removed, so that a precertificate
// and the corresponding final certificate share the same tbs_sha256.
var (
	oidSCTList          = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 11129, 2, 4, 2}
	oidPrecertPoison    = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 11129, 2, 4, 3}
	excludedTBSExtnOIDs = []asn1.ObjectIdentifier{oidSCTList, oidPrecertPoison}
)

var certificateRequestGVR = schema.GroupVersionResource{
	Group:    "cert-manager.io",
	Version:  "v1",
	Resource: "certificaterequests",
}

type inclusterFilter struct {
	client dynamic.Interface
	logger *slog.Logger
}

func newLogger() *slog.Logger {
	var level slog.Level
	if err := level.UnmarshalText([]byte(os.Getenv("INCLUSTER_FILTER_LOG_LEVEL"))); err != nil {
		level = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

func newInclusterFilter() (*inclusterFilter, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to get in-cluster config: %w", err)
	}
	client, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create dynamic client: %w", err)
	}
	return &inclusterFilter{
		client: client,
		logger: newLogger(),
	}, nil
}

// knownCerts holds the hashes of the certificates present in the cluster.
type knownCerts struct {
	// certSHA256 is the set of SHA-256 digests of the DER-encoded certificates.
	certSHA256 map[string]struct{}
	// tbsSHA256 is the set of SHA-256 digests of the TBSCertificates with the
	// SCT list and precertificate poison extensions removed.
	tbsSHA256 map[string]struct{}
}

func (k *knownCerts) contains(is api.Issuance) bool {
	if _, ok := k.certSHA256[is.CertSHA256]; ok {
		return true
	}
	if is.TBSSHA256 == "" {
		return false
	}
	_, ok := k.tbsSHA256[is.TBSSHA256]
	return ok
}

// tbsSHA256 returns the hex-encoded SHA-256 digest of the certificate's
// TBSCertificate with the SCT list and precertificate poison extensions removed,
// in the same way as Cert Spotter computes tbs_sha256.
//
// CT logs often contain only the precertificate, whose SHA-256 differs from that
// of the final certificate in the cluster. Comparing this digest allows matching
// a precertificate with its final certificate.
func tbsSHA256(cert *x509.Certificate) (string, error) {
	var tbs asn1.RawValue
	if rest, err := asn1.Unmarshal(cert.RawTBSCertificate, &tbs); err != nil {
		return "", fmt.Errorf("failed to parse TBSCertificate: %w", err)
	} else if len(rest) != 0 {
		return "", errors.New("trailing data after TBSCertificate")
	}
	if tbs.Class != asn1.ClassUniversal || tbs.Tag != asn1.TagSequence || !tbs.IsCompound {
		return "", errors.New("TBSCertificate is not a SEQUENCE")
	}

	var fields []byte
	for rest := tbs.Bytes; len(rest) > 0; {
		var field asn1.RawValue
		var err error
		rest, err = asn1.Unmarshal(rest, &field)
		if err != nil {
			return "", fmt.Errorf("failed to parse TBSCertificate field: %w", err)
		}
		if field.Class != asn1.ClassContextSpecific || field.Tag != 3 {
			fields = append(fields, field.FullBytes...)
			continue
		}

		// extensions [3] EXPLICIT Extensions
		exts, err := filterExtensions(field.Bytes)
		if err != nil {
			return "", err
		}
		b, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 3, IsCompound: true, Bytes: exts})
		if err != nil {
			return "", fmt.Errorf("failed to encode extensions: %w", err)
		}
		fields = append(fields, b...)
	}

	b, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSequence, IsCompound: true, Bytes: fields})
	if err != nil {
		return "", fmt.Errorf("failed to encode TBSCertificate: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// filterExtensions takes the DER encoding of Extensions (SEQUENCE OF Extension)
// and returns the same encoding without the excluded extensions.
func filterExtensions(der []byte) ([]byte, error) {
	var seq asn1.RawValue
	if rest, err := asn1.Unmarshal(der, &seq); err != nil {
		return nil, fmt.Errorf("failed to parse extensions: %w", err)
	} else if len(rest) != 0 {
		return nil, errors.New("trailing data after extensions")
	}
	if seq.Class != asn1.ClassUniversal || seq.Tag != asn1.TagSequence || !seq.IsCompound {
		return nil, errors.New("extensions is not a SEQUENCE")
	}

	var kept []byte
	for rest := seq.Bytes; len(rest) > 0; {
		var raw asn1.RawValue
		var err error
		rest, err = asn1.Unmarshal(rest, &raw)
		if err != nil {
			return nil, fmt.Errorf("failed to parse extension: %w", err)
		}
		var ext pkix.Extension
		if _, err := asn1.Unmarshal(raw.FullBytes, &ext); err != nil {
			return nil, fmt.Errorf("failed to parse extension: %w", err)
		}
		if isExcludedTBSExtension(ext.Id) {
			continue
		}
		kept = append(kept, raw.FullBytes...)
	}

	return asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSequence, IsCompound: true, Bytes: kept})
}

func isExcludedTBSExtension(id asn1.ObjectIdentifier) bool {
	return slices.ContainsFunc(excludedTBSExtnOIDs, id.Equal)
}

func (f *inclusterFilter) clusterCerts(ctx context.Context) (*knownCerts, error) {
	targetIssuerSet := make(map[string]struct{}, len(targetIssuers))
	for _, issuer := range targetIssuers {
		targetIssuerSet[issuer] = struct{}{}
	}

	list, err := f.client.Resource(certificateRequestGVR).Namespace("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list CertificateRequests: %w", err)
	}
	f.logger.Debug("listed CertificateRequests", "count", len(list.Items))

	known := &knownCerts{
		certSHA256: make(map[string]struct{}),
		tbsSHA256:  make(map[string]struct{}),
	}
	for _, item := range list.Items {
		spec, ok := item.Object["spec"].(map[string]any)
		if !ok {
			continue
		}
		issuerRef, ok := spec["issuerRef"].(map[string]any)
		if !ok {
			continue
		}
		kind, _ := issuerRef["kind"].(string)
		name, _ := issuerRef["name"].(string)
		if kind != targetKind {
			continue
		}
		if _, ok := targetIssuerSet[name]; !ok {
			continue
		}

		status, ok := item.Object["status"].(map[string]any)
		if !ok {
			continue
		}
		certStr, ok := status["certificate"].(string)
		if !ok || certStr == "" {
			f.logger.Debug("skipping CertificateRequest without certificate", "name", item.GetName(), "namespace", item.GetNamespace())
			continue
		}
		// dynamic client returns []byte fields as base64-encoded strings
		certPEM, err := base64.StdEncoding.DecodeString(certStr)
		if err != nil {
			f.logger.Warn("failed to decode certificate", "name", item.GetName(), "namespace", item.GetNamespace(), "error", err)
			continue
		}
		block, _ := pem.Decode(certPEM)
		if block == nil {
			f.logger.Warn("failed to PEM-decode certificate", "name", item.GetName(), "namespace", item.GetNamespace())
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			f.logger.Warn("failed to parse certificate", "name", item.GetName(), "namespace", item.GetNamespace(), "error", err)
			continue
		}
		sum := sha256.Sum256(cert.Raw)
		known.certSHA256[hex.EncodeToString(sum[:])] = struct{}{}

		tbs, err := tbsSHA256(cert)
		if err != nil {
			f.logger.Warn("failed to compute TBS hash", "name", item.GetName(), "namespace", item.GetNamespace(), "error", err)
			continue
		}
		known.tbsSHA256[tbs] = struct{}{}
	}
	return known, nil
}

func (f *inclusterFilter) Filter(issuances []api.Issuance) ([]api.Issuance, error) {
	known, err := f.clusterCerts(context.Background())
	if err != nil {
		return issuances, err
	}
	f.logger.Debug("collected fingerprints from cluster", "count", len(known.certSHA256), "tbs_count", len(known.tbsSHA256))

	filtered := issuances[:0]
	for _, is := range issuances {
		if known.contains(is) {
			f.logger.Debug("filtered out known issuance", "cert_sha256", is.CertSHA256, "tbs_sha256", is.TBSSHA256, "dns_names", is.Domains)
		} else {
			filtered = append(filtered, is)
		}
	}
	f.logger.Info("filter applied", "before", len(issuances), "after", len(filtered))
	return filtered, nil
}

func main() {
	f, err := newInclusterFilter()
	if err != nil {
		panic(err)
	}
	plugin.Serve(&plugin.ServeConfig{
		HandshakeConfig: filter.HandshakeConfig,
		Plugins: map[string]plugin.Plugin{
			filter.PluginKey: &filter.IssuanceFilterPlugin{Impl: f},
		},
	})
}
