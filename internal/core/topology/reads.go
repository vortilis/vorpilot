// Package topology provides resource dependency graph building.
// This file is how a build reads the cluster: several objects or lists at a
// time, and none of them twice.
package topology

import (
	"cmp"
	"context"
	"maps"
	"sync"
)

// InParallel calls do for 0..n-1, at most limit at a time, and returns when all
// are done.
func InParallel(n, limit int, do func(i int)) {
	free := make(chan struct{}, max(limit, 1))
	var running sync.WaitGroup
	for i := range n {
		free <- struct{}{}
		running.Go(func() {
			defer func() { <-free }()
			do(i)
		})
	}
	running.Wait()
}

// getAll fetches several objects. Each request is either in the result, by the
// node's ID, or among the errors: also one there was no time for.
func getAll(ctx context.Context, crawler Crawler, requests []ResourceRef, limit int) (map[string]*Node, []PartialError) {
	results := make(map[string]*Node, len(requests))
	var errors []PartialError
	var mu sync.Mutex
	InParallel(len(requests), limit, func(i int) {
		req := requests[i]
		node, err := crawler.GetResource(ctx, req.ResourceType, req.Namespace, req.Name)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			errors = append(errors, NotRead(crawler, req, err))
			return
		}
		results[node.ID] = node
	})
	return results, errors
}

// NotRead is the error of an object that could not be read. It names that object,
// not the node it was read for: the user is told it is not on the graph.
func NotRead(crawler Crawler, ref ResourceRef, err error) PartialError {
	kind := cmp.Or(ref.Kind, crawler.ResourceTypeToKind(ref.ResourceType))
	return PartialError{ResourceID: MakeNodeID(kind, ref.Namespace, ref.Name), Message: err.Error(), Code: classifyError(err)}
}

// NotListed is the error of a list that could not be made, named like NotRead's;
// no namespace is the whole cluster.
func NotListed(resourceType, namespace string, err error) PartialError {
	return PartialError{ResourceID: resourceType + "/" + namespace, Message: err.Error(), Code: classifyError(err)}
}

// listAll makes several lists. Each request is either in the result, by its
// key, or among the errors: also one there was no time for.
func listAll(ctx context.Context, crawler Crawler, requests []ListRequest, limit int) (map[string][]*Node, []PartialError) {
	results := make(map[string][]*Node, len(requests))
	var errors []PartialError
	var mu sync.Mutex
	InParallel(len(requests), limit, func(i int) {
		req := requests[i]
		nodes, err := crawler.ListResources(ctx, req.ResourceType, req.Namespace, req.LabelSelector)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			errors = append(errors, NotListed(req.ResourceType, req.Namespace, err))
			return
		}
		results[req.Key] = nodes
	})
	return results, errors
}

// readOnce is the crawler of one build: the matchers of a graph ask for the same
// things over and over, the routes of a namespace for each of its Services, the
// owner for each of its pods.
type readOnce struct {
	Crawler
	mu    sync.Mutex
	reads map[string]*reading
	types map[string]func() (string, error)
}

type reading struct {
	once  sync.Once
	nodes []*Node
	err   error
}

func newReadOnce(crawler Crawler) *readOnce {
	return &readOnce{Crawler: crawler, reads: map[string]*reading{}, types: map[string]func() (string, error){}}
}

// ResourceTypeOf asks once: a kind the cluster does not have may cost a reading
// of its whole discovery.
func (c *readOnce) ResourceTypeOf(ctx context.Context, group, kind string) (string, error) {
	c.mu.Lock()
	known := c.types[group+"/"+kind]
	if known == nil {
		known = sync.OnceValues(func() (string, error) { return c.Crawler.ResourceTypeOf(ctx, group, kind) })
		c.types[group+"/"+kind] = known
	}
	c.mu.Unlock()
	return known()
}

func (c *readOnce) read(ctx context.Context, key string, read func() ([]*Node, error)) ([]*Node, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	known := c.reads[key]
	if known == nil {
		known = &reading{}
		c.reads[key] = known
	}
	c.mu.Unlock()
	known.once.Do(func() { known.nodes, known.err = read() })
	if known.err != nil {
		return nil, known.err
	}
	// The matchers write a node's summary and status: each caller has its own.
	nodes := make([]*Node, len(known.nodes))
	for i, node := range known.nodes {
		own := *node
		own.Summary = maps.Clone(node.Summary)
		if own.Summary == nil {
			own.Summary = map[string]string{}
		}
		nodes[i] = &own
	}
	return nodes, nil
}

func (c *readOnce) GetResource(ctx context.Context, resourceType, namespace, name string) (*Node, error) {
	nodes, err := c.read(ctx, "get "+resourceType+"/"+namespace+"/"+name, func() ([]*Node, error) {
		node, err := c.Crawler.GetResource(ctx, resourceType, namespace, name)
		return []*Node{node}, err
	})
	if err != nil {
		return nil, err
	}
	return nodes[0], nil
}

// ListResources keeps every list to the end of the build but that of all pods
// of a namespace. It is large, and only the root of a graph may ask for it, once:
// a claim nothing else tells the users of, or a policy of the whole namespace.
func (c *readOnce) ListResources(ctx context.Context, resourceType, namespace, labelSelector string) ([]*Node, error) {
	list := func() ([]*Node, error) { return c.Crawler.ListResources(ctx, resourceType, namespace, labelSelector) }
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if resourceType == "pods" && labelSelector == "" {
		return list()
	}
	return c.read(ctx, "list "+resourceType+"/"+namespace+"?"+labelSelector, list)
}

func (c *readOnce) GetResourcesBatch(ctx context.Context, requests []ResourceRef, limit int) (map[string]*Node, []PartialError) {
	return getAll(ctx, c, requests, limit)
}

func (c *readOnce) ListResourcesMultiple(ctx context.Context, requests []ListRequest, limit int) (map[string][]*Node, []PartialError) {
	return listAll(ctx, c, requests, limit)
}
