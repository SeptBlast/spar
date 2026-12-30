package cloudtest

import (
	"encoding/base64"
	"fmt"
)

// The identifiers of the scripted accounts.
const (
	ARN          = "arn:aws:eks:ap-south-1:123456789012:cluster/uat"
	EKSServer    = "https://ABC.gr7.ap-south-1.eks.amazonaws.com"
	Subscription = "11111111-2222-3333-4444-555555555555"
	Tenant       = "99999999-8888-7777-6666-555555555555"
	AKSServerID  = "6dae42f8-4368-4678-94ff-3960e28e3630"
	AKSServer    = "https://aks-dns-1.hcp.centralindia.azmk8s.io:443"
	AKSID        = "/subscriptions/" + Subscription + "/resourcegroups/rg1/providers/Microsoft.ContainerService/managedClusters/prod"
)

// EKS scripts profile "work" with the one cluster uat in ap-south-1.
func (f *Fake) EKS(ca []byte) {
	f.Out("aws configure list-profiles", "default\nwork\nhas space\n")
	f.Out("aws configure get region --profile work", "ap-south-1\n")
	f.Out("aws eks list-clusters --region ap-south-1 --output json --profile work", `{"clusters":["uat"]}`)
	f.Out("aws eks describe-cluster --name uat --region ap-south-1 --output json --profile work",
		fmt.Sprintf(`{"cluster":{"arn":%q,"endpoint":%q,"certificateAuthority":{"data":%q}}}`,
			ARN, EKSServer, base64.StdEncoding.EncodeToString(ca)))
}

// GKE scripts the default project proj-one with the one cluster main.
func (f *Fake) GKE(ca []byte) {
	f.Out("gcloud config get-value project", "proj-one\n")
	f.Out("gcloud projects list --format=json", `[{"projectId":"proj-one","name":"One"},{"projectId":"proj-two","name":"proj-two"}]`)
	f.Out("gcloud container clusters list --project=proj-one --format=json",
		fmt.Sprintf(`[{"name":"main","location":"asia-south1","endpoint":"34.1.2.3","masterAuth":{"clusterCaCertificate":%q}}]`,
			base64.StdEncoding.EncodeToString(ca)))
}

// AKS scripts one subscription with an Entra ID cluster "prod" and a cluster
// "legacy" that only has local accounts.
func (f *Fake) AKS(ca []byte) {
	account := fmt.Sprintf(`{"id":%q,"name":"Pay-As-You-Go","isDefault":true}`, Subscription)
	f.Out("az account list --output json", "["+account+"]")
	f.Out("az account show --output json", account)
	f.Out("az aks list --subscription "+Subscription+" --output json", fmt.Sprintf(`[
		{"id":%q,"name":"prod","resourceGroup":"rg1","location":"centralindia","fqdn":"aks-dns-1.hcp.centralindia.azmk8s.io","aadProfile":{"managed":true}},
		{"id":"/subscriptions/%s/resourcegroups/rg1/providers/Microsoft.ContainerService/managedClusters/legacy","name":"legacy","resourceGroup":"rg1","location":"centralindia","fqdn":"legacy.hcp.centralindia.azmk8s.io","aadProfile":null}
	]`, AKSID, Subscription))
	f.Out("az aks get-credentials --subscription "+Subscription+" --resource-group rg1 --name prod --file - --only-show-errors",
		fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: prod
clusters:
- name: prod
  cluster: {server: %q, certificate-authority-data: %s}
contexts:
- name: prod
  context: {cluster: prod, user: clusterUser_rg1_prod}
users:
- name: clusterUser_rg1_prod
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: kubelogin
      args: [get-token, --login, devicecode, --server-id, %s, --tenant-id, %s]
      env: null
`, AKSServer, base64.StdEncoding.EncodeToString(ca), AKSServerID, Tenant))
}
