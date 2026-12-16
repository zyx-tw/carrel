package carrel

import (
	"context"
	"slices"
	"sync"
	"time"
)

// What an image of the contract has on a site, as catalog_get says it, when
// that is not what the contract says (#1823).
const (
	// imageVendor is the plain system of its vendor: the node's template was
	// not prepared, so it has none of the development tools.
	imageVendor = "vendor"
	// imageUnknown is a VM image no node has answered for.
	imageUnknown = "unknown"
)

// nodeImages is what one node said it can make machines from: the software
// of each VM image, and the container images. ct is nil when the node could
// not read its container templates.
type nodeImages struct {
	at time.Time
	vm map[string]string
	ct []string
}

const (
	// nodeImagesTTL is how long an answer counts. Images change when an
	// admin imports one, so catalog_get rarely waits for a node.
	nodeImagesTTL = time.Minute
	// nodeImagesWait is how long catalog_get and a placement wait for a
	// node that does not answer, before they use what it said last.
	nodeImagesWait = 5 * time.Second
)

// readNodeImages takes the images from an inventory. A node whose programs
// are older does not report them, and ok is false. A private site's node is
// its owner's, so only the words carrel knows are taken.
func readNodeImages(inventory D) (nodeImages, bool) {
	reported, ok := inventory["images"].(map[string]any)
	if !ok {
		return nodeImages{}, false
	}
	out := nodeImages{at: time.Now(), vm: map[string]string{}}
	for name, environment := range obj(reported["vm"]) {
		switch v := str(environment); v {
		case "minimal", "development", imageVendor:
			out.vm[name] = v
		default:
			out.vm[name] = imageUnknown
		}
	}
	if list, ok := reported["ct"].([]any); ok {
		out.ct = []string{}
		for _, name := range list {
			out.ct = append(out.ct, str(name))
		}
	}
	return out, true
}

// noteImages keeps what an inventory says of the node's images.
func (p *Platform) noteImages(n nodeRef, inventory any) {
	read, ok := readNodeImages(obj(inventory))
	if !ok {
		return
	}
	p.imagesMu.Lock()
	defer p.imagesMu.Unlock()
	if p.images == nil {
		p.images = map[string]nodeImages{}
	}
	p.images[n.Target] = read
}

func (p *Platform) notedImages(n nodeRef) (nodeImages, bool) {
	p.imagesMu.Lock()
	defer p.imagesMu.Unlock()
	known, ok := p.images[n.Target]
	return known, ok
}

// nodeImages is what each of the nodes can make machines from, by node name.
// A node that never said is absent.
func (e *Execution) nodeImages(nodes []nodeRef) map[string]nodeImages {
	var wg sync.WaitGroup
	for _, n := range nodes {
		if known, ok := e.P.notedImages(n); ok && time.Since(known.at) < nodeImagesTTL {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(e.Ctx, nodeImagesWait)
			defer cancel()
			// fetchInventory notes the images, also when this wait is over
			// first. A node that fails keeps what it said last.
			_ = attempt(func() {
				_, _, err := e.P.inventoryCache(n.Target).Get(ctx, 2*time.Second, func(ctx context.Context) (any, error) {
					return e.P.fetchInventory(ctx, n)
				})
				must(err)
			})
		}()
	}
	wg.Wait()
	out := map[string]nodeImages{}
	for _, n := range nodes {
		if known, ok := e.P.notedImages(n); ok {
			out[n.Name] = known
		}
	}
	return out
}

// catalogImages is what catalog_get shows for the whole service.
func (e *Execution) catalogImages() []D {
	nodes := []nodeRef{}
	for _, s := range e.P.Sites() {
		nodes = append(nodes, s.refs()...)
	}
	return imagesOn(nodes, e.nodeImages(nodes))
}

// siteImages is what one site has, for a service with more than one.
func (e *Execution) siteImages(s site) []D {
	out := []D{}
	for _, i := range imagesOn(s.refs(), e.nodeImages(s.refs())) {
		out = append(out, pick(i, "name", "kind", "environment"))
	}
	return out
}

// imagesOn is the contract's images as the nodes really have them: one
// that no node has is left out, and the software of a VM image is what a
// machine made from it gets. Where nodes differ, the lesser answer holds,
// since carrel picks the node.
func imagesOn(nodes []nodeRef, reported map[string]nodeImages) []D {
	out := []D{}
	for _, i := range dicts(Contract["images"]) {
		name, held, silent := str(i["name"]), 0, 0
		environment := ""
		for _, n := range nodes {
			r, ok := reported[n.Name]
			if !ok || (i["kind"] == "ct" && r.ct == nil) {
				silent++
				continue
			}
			if i["kind"] == "ct" {
				if slices.Contains(r.ct, name) {
					held++
				}
				continue
			}
			if on, ok := r.vm[name]; ok {
				held++
				if environment == "" || on != str(i["environment"]) {
					environment = on
				}
			}
		}
		if held == 0 && silent == 0 {
			continue
		}
		row := clone(i)
		if i["kind"] == "vm" {
			if held == 0 {
				environment = imageUnknown
			}
			row["environment"] = environment
		}
		out = append(out, row)
	}
	return out
}

// nodesWithoutImage are the nodes of site s that cannot make a machine from
// one of the images, which Place must skip. A node that never said is not
// skipped. When every node lacks one, the request fails here, before
// anything is reserved, rather than on the node.
func (e *Execution) nodesWithoutImage(s site, machines ...D) []string {
	nodes := s.refs()
	reported := e.nodeImages(nodes)
	without := []string{}
	for _, m := range machines {
		if parseImage(str(m["image"])).scope == "tenant" || m["branch_of"] != nil {
			continue // its disk is an import, or a copy on its parent's node
		}
		lacking := 0
		for _, n := range nodes {
			r, ok := reported[n.Name]
			if !ok {
				continue
			}
			_, has := r.vm[str(m["image"])]
			if m["kind"] == "ct" {
				has = r.ct == nil || slices.Contains(r.ct, str(m["image"]))
			}
			if !has {
				lacking++
				without = append(without, n.Name)
			}
		}
		if lacking > 0 && lacking == len(nodes) {
			fail("unsupported", "Site "+s.Name+" does not have the image "+str(m["image"])+"; catalog_get lists the ones it has",
				D{"site": s.Name, "image": m["image"], "kind": m["kind"], "recovery": "revise_request"})
		}
	}
	return without
}
