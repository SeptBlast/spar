package core

import (
	"context"
	"errors"
	"maps"
	"strings"

	"k8s.io/client-go/openapi"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/schema"
)

// SchemaMarker is schema.Marker.
type SchemaMarker = schema.Marker

// YAMLValidation is the outcome of ValidateYAML. Without a schema Available is
// false, Reason says why, and only YAML syntax has been checked.
type YAMLValidation struct {
	Available bool           `json:"available"`
	Reason    string         `json:"reason"`
	Markers   []SchemaMarker `json:"markers"`
}

// cachedSchema is a parsed OpenAPI document and the URL it came from, which
// holds a hash of its content.
type cachedSchema struct {
	url string
	doc *schema.Document
}

// ValidateYAML checks a manifest against the OpenAPI v3 schema the connected
// cluster serves for its apiVersion and kind, custom resources included. It
// only reads (GET /openapi/v3), so it works on read-only clusters and runs no
// admission webhooks, and the manifest never leaves the app. A schema that
// cannot be had is not an error: nothing is to block Apply.
func (c *Core) ValidateYAML(ctx context.Context, clusterID, yaml string) (YAMLValidation, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return YAMLValidation{}, err
	}
	m, markers := schema.ParseManifest(yaml)
	if m == nil {
		return YAMLValidation{Available: true, Markers: markers}, nil
	}
	unavailable := func(reason string) (YAMLValidation, error) {
		return YAMLValidation{Reason: reason, Markers: []SchemaMarker{}}, nil
	}
	doc, err := c.schemaFor(ctx, clusterID, conn, m)
	if errors.Is(err, errNoSchema) {
		return unavailable("the cluster serves no schema for " + m.APIVersion)
	}
	if err != nil {
		e := apierr.As(c.apiError(clusterID, conn, err))
		if e.Code == apierr.AuthExpired {
			return YAMLValidation{}, e
		}
		return unavailable("the cluster's schema could not be read: " + e.Message)
	}
	markers, found := doc.Validate(ctx, m)
	if !found {
		return unavailable("the cluster serves no schema for " + m.APIVersion + " " + m.Kind)
	}
	if markers == nil {
		markers = []SchemaMarker{}
	}
	return YAMLValidation{Available: true, Markers: markers}, nil
}

// forgetSchemas drops a cluster's parsed schemas.
func (c *Core) forgetSchemas(clusterID string) {
	c.schemaMu.Lock()
	defer c.schemaMu.Unlock()
	maps.DeleteFunc(c.schemas, func(key string, _ cachedSchema) bool {
		return strings.HasPrefix(key, clusterID+"\x00")
	})
}

// errNoSchema is a group and version the cluster serves no schema for.
var errNoSchema = errors.New("no schema")

// schemaFor is the OpenAPI document of the manifest's group and version, or
// errNoSchema. The index is read each time, so a changed CRD
// is noticed; a document is only downloaded when its hash changed.
func (c *Core) schemaFor(ctx context.Context, clusterID string, conn *cluster.Conn, m *schema.Manifest) (*schema.Document, error) {
	paths, err := openapi.ToClientWithContext(conn.Kube.Discovery().OpenAPIV3()).PathsWithContext(ctx)
	if err != nil {
		return nil, err
	}
	group, version := m.GroupVersion()
	path := "apis/" + group + "/" + version
	if group == "" {
		path = "api/" + version
	}
	gv, ok := paths[path]
	if !ok {
		return nil, errNoSchema
	}
	key, url := clusterID+"\x00"+path, gv.ServerRelativeURL()
	c.schemaMu.Lock()
	cached := c.schemas[key]
	c.schemaMu.Unlock()
	if cached.url == url {
		return cached.doc, nil
	}
	b, err := gv.SchemaWithContext(ctx, "application/json")
	if err != nil {
		return nil, err
	}
	doc, err := schema.ParseDocument(b)
	if err != nil {
		return nil, apierr.New(apierr.Internal, "%v", err)
	}
	c.schemaMu.Lock()
	c.schemas[key] = cachedSchema{url: url, doc: doc}
	c.schemaMu.Unlock()
	return doc, nil
}
