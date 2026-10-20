package cluster

import (
	"net/url"
	"strings"
)

// Providers reported in Info.Provider (spec §6.3).
const (
	ProviderEKS     = "eks"
	ProviderGKE     = "gke"
	ProviderAKS     = "aks"
	ProviderGeneric = "generic"
)

// DetectProvider classifies a cluster from its API server URL and context
// name alone, without any cloud call:
//
//	arn:aws*:eks: context, or *.eks.amazonaws.com server -> eks
//	gke_ context, or *.gke.goog server                   -> gke
//	*.azmk8s.io server                                   -> aks
//	anything else (RKE2, k3s, kubeadm, ...)              -> generic
func DetectProvider(server, contextName string) string {
	host := serverHost(server)
	switch {
	case isEKSARN(contextName), hasDomain(host, "eks.amazonaws.com"):
		return ProviderEKS
	case strings.HasPrefix(contextName, "gke_"), hasDomain(host, "gke.goog"):
		return ProviderGKE
	case hasDomain(host, "azmk8s.io"):
		return ProviderAKS
	}
	return ProviderGeneric
}

// isEKSARN matches arn:<partition>:eks:..., covering aws, aws-cn and aws-us-gov.
func isEKSARN(s string) bool {
	parts := strings.SplitN(s, ":", 4)
	return len(parts) == 4 && parts[0] == "arn" && strings.HasPrefix(parts[1], "aws") && parts[2] == "eks"
}

func serverHost(server string) string {
	u, err := url.Parse(server)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// hasDomain reports whether host is a subdomain of domain.
func hasDomain(host, domain string) bool {
	return strings.HasSuffix(host, "."+domain)
}
