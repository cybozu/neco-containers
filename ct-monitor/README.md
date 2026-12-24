# ct-monitor

[ct-monitor](https://github.com/Hsn723/ct-monitor) monitors [Certificate Transparency](https://certificate.transparency.dev/) logs via the [Cert Spotter](https://sslmate.com/certspotter/) API and sends email alerts when new certificate issuances are observed for configured domains.

## Plugins

Plugins are executables that implement the `IssuanceFilter` interface from `github.com/Hsn723/ct-monitor/filter`. They receive a list of issuances and return a filtered list. Plugins are placed under the `plugin/` directory and built into the container image at `/plugins/`.

### incluster-filter

Filters out issuances that match a certificate already present in the cluster. An issuance matches if either of the following matches:

- `cert_sha256`: SHA256 of the full certificate DER.
- `tbs_sha256`: SHA256 of the TBSCertificate with the SCT list (`1.3.6.1.4.1.11129.2.4.2`) and precertificate poison (`1.3.6.1.4.1.11129.2.4.3`) extensions removed.

CT logs often contain only the precertificate, and Cert Spotter then returns the precertificate's digest as `cert_sha256`, which never matches the final certificate in the cluster.
`tbs_sha256` is the same for a precertificate and its final certificate, so comparing it avoids such false alerts. Only CertificateRequests issued by the following ClusterIssuers are considered:

- `clouddns`
- `clouddns-letsencrypt`

The filter requires `get` and `list` permissions on `certificaterequests.cert-manager.io` across all namespaces.

## Docker image

The container image includes:

- `/ct-monitor` — the ct-monitor binary
- `/plugins/incluster-filter` — the incluster-filter plugin binary
