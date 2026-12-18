package carrel

// Adoption (#1970): machine_import with site takes a stopped VM that already
// sits on a node of the tenant's private site. Nothing is copied: the node
// renumbers the guest to the VMID carrel allocated (adopt_guest), and the
// import's own steps (tags, network, reconcile, verification) follow. The
// host's root marks each guest it gives with the tag carrel-adopt; the node
// refuses any other.

// adoptSite is the active private site name of tenant t.
func (e *Execution) adoptSite(t D, name string) site {
	for _, s := range e.P.privateSites(siteActive) {
		if s.Name == name && s.Owner == integer(t["n"]) {
			return s
		}
	}
	fail("not_found", "The tenant has no active private site of this name; adoption takes guests of the tenant's own private site only", D{"site": name, "recovery": "revise_request"})
	return site{}
}

// adoptRead finds the guest on a node of the private site and reads it there
// with adopt_read. It returns what importPlan reads from a source: the guest
// (status and HA), its configuration and its storages' types, plus the node
// and the node's guest storage. A guest the node refuses fails here, before
// anything is reserved.
func (e *Execution) adoptRead(t D, name string, vmid int) (D, D, map[string]string, nodeRef, string) {
	st := e.adoptSite(t, name)
	for _, node := range st.refs() {
		out := obj(e.Call(D{"op": "adopt_read", "guest": vmid}, node.Target))
		if out["found"] != true {
			if out["ct"] == true {
				fail("invalid", "The guest is a container; adoption takes virtual machines only", D{"recovery": "revise_request"})
			}
			continue
		}
		if reason := str(out["refusal"]); reason != "" {
			failSaying("conflict", "", "The node refuses to adopt this guest: {reason}", D{"reason": reason}, D{"recovery": "resolve_prerequisite", "node": node.Name})
		}
		types := map[string]string{}
		for k, v := range obj(out["storage_types"]) {
			types[k] = str(v)
		}
		storage := str(out["storage_id"])
		if storage == "" {
			fail("backend_unavailable", "The node does not report its guest storage", D{"recovery": "retry_infrastructure", "node": node.Name})
		}
		guest := D{"status": str(out["status"])}
		if out["ha"] == true {
			guest["hastate"] = "managed"
		}
		return guest, obj(out["config"]), types, node, storage
	}
	fail("not_found", "No node of the private site has a virtual machine of this number", D{"site": name, "recovery": "revise_request"})
	return nil, nil, nil, nodeRef{}, ""
}

// adoptPlace admits the guest on the node that already holds it.
func (e *Execution) adoptPlace(node nodeRef, cpu, memory, disk float64) (nodeRef, D) {
	if e.drained(node.Name) {
		fail("conflict", "The node of this guest is drained", D{"recovery": "resolve_prerequisite", "node": node.Name})
	}
	var admission D
	if f := attempt(func() { admission, _ = e.admitOn(node, cpu, memory, disk, nil, false) }); f != nil {
		if failure, ok := f.(Failure); ok && obj(failure.Result["error"])["code"] == "capacity_exhausted" {
			fail("conflict", "The node of this guest has no room for it", merge(pick(obj(failure.Result["error"]), "dimension", "requested", "remaining"), D{"recovery": "resolve_prerequisite", "node": node.Name}))
		}
		panic(f)
	}
	return node, admission
}

// adoptTarget is the node of an adoption job, found among the private
// site's nodes: they are not in Nodes, which lists the lab's.
func (e *Execution) adoptTarget(job D) string {
	for _, s := range e.P.privateSites(siteActive) {
		if s.Name != str(job["site"]) {
			continue
		}
		for _, n := range s.refs() {
			if n.Name == str(job["target_node"]) {
				return n.Target
			}
		}
	}
	fail("conflict", "The private site of this adoption is no longer active", D{"site": job["site"], "recovery": "resolve_prerequisite"})
	return ""
}
