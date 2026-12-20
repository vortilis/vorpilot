// kubeconfig_edit_sync.go — the two edits a sync's write makes beside adding
// entries, through the kubeconfig page's editor (one edit, a backup, Undo):
//
//   - replace-cluster: a marked cluster of a changed entry gets the address
//     and the certificate authority its cloud's CLI writes now — the CA
//     removed when the CLI writes none — and loses certificate-authority and
//     insecure-skip-tls-verify, which would override the CA. Its name, its
//     marker, the fields it has besides and every context and user stay. It
//     is internal to the sync: the page's own edits never change a cluster's
//     fields (KubeconfigEditRequest has no such operation);
//   - the deletion of a gone entry: its marked contexts go; its marked
//     clusters and users are candidates, each kept when a context in effect
//     still uses its name. No unmarked entry is taken with them — a cluster the
//     person pointed a context of their own at stays (unlike the page's
//     delete, nothing hangs on the selection here).
package backend

import (
	"encoding/base64"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	kyaml "sigs.k8s.io/kustomize/kyaml/yaml"
)

// planReplaceCluster sets cluster name of change's file to server and ca
// (nil: no CA), as the YAML and as client-go's Config.
func planReplaceCluster(change *fileChange, name, server string, ca []byte) {
	encoded := ""
	if len(ca) > 0 {
		encoded = base64.StdEncoding.EncodeToString(ca)
	}
	change.yaml = append(change.yaml, func(d *kubeconfigDocument) error { return d.setClusterAddress(name, server, encoded) })
	change.config = append(change.config, func(c *clientcmdapi.Config) {
		cluster := c.Clusters[name]
		if cluster == nil {
			return // the YAML edit fails first: the entry is not there
		}
		cluster.Server, cluster.CertificateAuthorityData = server, nil
		if len(ca) > 0 {
			cluster.CertificateAuthorityData = append([]byte{}, ca...)
		}
		cluster.CertificateAuthority, cluster.InsecureSkipTLSVerify = "", false
	})
}

// setClusterAddress sets cluster name's server and certificate-authority-data
// ("" removes it) and removes certificate-authority and insecure-skip-tls-verify.
func (d *kubeconfigDocument) setClusterAddress(name, server, caData string) error {
	entry, _ := d.findEntry(kindCluster, name)
	if entry == nil {
		return errEntryNotFound
	}
	body := mapValue(entry, kindCluster)
	if body == nil || body.Kind != kyaml.MappingNode {
		return errEntryNotFound
	}
	setMapString(body, "server", server)
	if caData == "" {
		removeMapKey(body, "certificate-authority-data")
	} else {
		setMapString(body, "certificate-authority-data", caData)
	}
	removeMapKey(body, "certificate-authority")
	removeMapKey(body, "insecure-skip-tls-verify")
	return nil
}

// deleteMarked works out the deletion of marked entries: contexts go,
// clusters and users go unless a context in effect afterwards uses one of
// their name — an overridden one too: the sync's files include targets not
// selected, where a context of that file names it when the file is used
// alone. Every entry must still be in its file.
func (set *kubeconfigEditSet) deleteMarked(contexts, candidates []KubeconfigEntryRef) (*deletion, error) {
	all := set.definitions()
	byRef := map[KubeconfigEntryRef]entryDefinition{}
	for _, definition := range all {
		byRef[definition.ref] = definition
	}
	d := &deletion{deleted: map[KubeconfigEntryRef]bool{}}
	maybe := map[KubeconfigEntryRef]bool{}
	for _, ref := range append(append([]KubeconfigEntryRef{}, contexts...), candidates...) {
		if _, ok := byRef[ref]; !ok {
			return nil, editError(editFileChanged, "%s %q is no longer in that file.", ref.Kind, ref.Name)
		}
		if ref.Kind == kindContext {
			d.deleted[ref] = true
		} else {
			maybe[ref] = true
		}
	}
	d.keepUsed(set, maybe)
	d.reveal(all)
	d.sortPreview()
	return d, nil
}
