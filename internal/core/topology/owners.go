// Package topology provides resource dependency graph building.
// This file finds what runs a pod: its owner, the owner of that one, and so on.
package topology

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// OwnerResource is what to read an owner of an object by. The type of one in a
// group of its own, an operator's, is the cluster's to name. When it cannot, the
// likely name is asked for, and the error of that says why.
func OwnerResource(ctx context.Context, crawler Crawler, ref OwnerRef, namespace string) ResourceRef {
	owner := ResourceRef{
		ResourceType: crawler.KindToResourceType(ref.Kind), Kind: ref.Kind, Namespace: namespace, Name: ref.Name,
	}
	group, _, grouped := strings.Cut(ref.APIVersion, "/")
	if !grouped || !strings.Contains(group, ".") {
		return owner
	}
	if known, err := crawler.ResourceTypeOf(ctx, group, ref.Kind); err == nil {
		owner.ResourceType = known
	} else if !strings.Contains(owner.ResourceType, ".") {
		owner.ResourceType = group + "." + owner.ResourceType
	}
	return owner
}

// OwnersOf are the owners of an object, the nearest first, by the first
// reference of each. The error, when there is one, is about the owner after
// these, which could not be read; one that is gone is not an error.
func OwnersOf(ctx context.Context, crawler Crawler, node *Node) ([]*Node, *PartialError) {
	var owners []*Node
	seen := map[string]bool{node.ID: true}
	for current := node; ; {
		refs := crawler.ParseOwnerReferences(current.Object)
		if len(refs) == 0 || refs[0].Kind == "Node" { // a node's static pod runs by itself
			return owners, nil
		}
		ref := OwnerResource(ctx, crawler, refs[0], current.Namespace)
		owner, err := crawler.GetResource(ctx, ref.ResourceType, ref.Namespace, ref.Name)
		if err != nil {
			failed := NotRead(crawler, ref, err)
			if failed.Code == ErrorNotFound {
				return owners, nil
			}
			return owners, &failed
		}
		if seen[owner.ID] {
			return owners, nil
		}
		seen[owner.ID] = true
		owners = append(owners, owner)
		current = owner
	}
}

// TopOwners are what runs the pods, each once: the last owner that could be
// read, or the pod itself.
func TopOwners(ctx context.Context, crawler Crawler, pods []*Node, limit int) ([]*Node, []PartialError) {
	var tops []*Node
	var errors []PartialError
	var mu sync.Mutex
	InParallel(len(pods), limit, func(i int) {
		owners, failed := OwnersOf(ctx, crawler, pods[i])
		top := pods[i]
		if len(owners) > 0 {
			top = owners[len(owners)-1]
		}
		mu.Lock()
		defer mu.Unlock()
		if failed != nil {
			if !slices.Contains(errors, *failed) {
				errors = append(errors, *failed)
			}
			if len(owners) == 0 {
				return // of the pod nothing is known
			}
		}
		if !slices.ContainsFunc(tops, func(known *Node) bool { return known.ID == top.ID }) {
			tops = append(tops, top)
		}
	})
	slices.SortFunc(tops, func(a, b *Node) int { return strings.Compare(a.ID, b.ID) })
	return tops, errors
}
