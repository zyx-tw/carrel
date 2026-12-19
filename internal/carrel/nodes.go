package carrel

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Nodes come from config "nodes" (PLAN 15.15): each entry names a PVE node and
// the SSH alias of its node adapter. Every machine record names its node.
type nodeRef struct {
	Name, Target string
	// OwnerHost marks a node of a site its owner places on: the host is the
	// owner's, often small, so admission scales the memory reserve to it
	// (#1200).
	OwnerHost bool
}

var nodeName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// UnplacedMachines names machine records whose node is not configured. The
// control plane refuses to start with any: a request for such a machine
// would fail and its capacity would count nowhere.
func UnplacedMachines(s *Store, c Config) []string {
	names := map[string]bool{}
	for _, n := range c.Nodes {
		names[n.Name] = true
	}
	// A paired site's nodes live in the database, not the configuration: its
	// machines are placed, in any state of the site, a revoked one included,
	// whose machine records stay (#1103). Without this a single private
	// machine stopped carrel from starting.
	for _, v := range s.pairedSites() {
		for _, n := range v.Nodes {
			names[pairedNodeName(v.ID, n.Name)] = true
		}
	}
	out := []string{}
	for _, m := range s.Objects("machines") {
		if !names[str(m["node"])] {
			out = append(out, str(m["name"]))
		}
	}
	return out
}

func (p *Platform) Nodes() []nodeRef {
	out := []nodeRef{}
	for _, n := range p.nodeConfigs() {
		out = append(out, nodeRef{Name: n.Name, Target: n.Target})
	}
	return out
}

// starSiteRefusals say why a machine on a star site that is not active
// takes no call, by whether its owner placed the site (a private site, not
// a remote lab site) and the site's state.
var starSiteRefusals = map[[2]any]string{
	{true, siteRevoked}:  "The private site of this machine is revoked; its machine records are kept (machines_kept)",
	{true, sitePending}:  "The private site of this machine is not active yet",
	{true, siteHeld}:     "The private site of this machine is held after a control plane restore; an administrator lifts the hold",
	{false, siteRevoked}: "The remote lab site of this machine is revoked; its machine records are kept (machines_kept)",
	{false, sitePending}: "The remote lab site of this machine is not active yet",
	{false, siteHeld}:    "The remote lab site of this machine is held after a control plane restore; an administrator lifts the hold",
}

// nodeOf returns the node that holds a machine.
func (p *Platform) nodeOf(m D) nodeRef {
	n, ok := p.lookupNode(m)
	if !ok {
		// A machine kept on a revoked or pending star site is not an
		// infrastructure fault: name the site (#1198, #1651).
		for _, s := range p.starSites(sitePending, siteActive, siteRevoked) {
			if s.admits(m) {
				state := p.privateSiteState(s)
				if state == siteActive {
					continue
				}
				msg := starSiteRefusals[[2]any{s.ownerPlaced(), state}]
				if msg == "" {
					msg = starSiteRefusals[[2]any{s.ownerPlaced(), siteRevoked}]
				}
				fail("backend_unavailable", msg, D{"site": s.Name, "site_state": state, "recovery": "contact_administrator"})
			}
		}
		fail("backend_unavailable", "The machine's node is not configured", D{"recovery": "retry_infrastructure"})
	}
	return n
}

// revokedSiteOf finds the revoked star site that keeps a machine record,
// when the machine's node no longer resolves (#1201).
func (p *Platform) revokedSiteOf(m D) (site, bool) {
	if _, ok := p.lookupNode(m); ok {
		return site{}, false
	}
	for _, s := range p.starSites(siteRevoked) {
		if s.admits(m) {
			return s, true
		}
	}
	return site{}, false
}

// nodeNameOf names the node behind an SSH target, or the target itself.
func (p *Platform) nodeNameOf(target string) string {
	for _, n := range p.Nodes() {
		if n.Target == target {
			return n.Name
		}
	}
	return target
}

// lookupNode finds the node that holds a machine: a lab node, or a node of
// an active private site that belongs to the machine's tenant (#1098). A
// pending or revoked site's node has no route, so its machines have none.
func (p *Platform) lookupNode(m D) (nodeRef, bool) {
	name := str(m["node"])
	for _, n := range p.Nodes() {
		if n.Name == name {
			return n, true
		}
	}
	for _, s := range p.privateSites(siteActive) {
		if s.Owner == integer(m["tenant_n"]) && s.has(name) {
			for _, n := range s.refs() {
				if n.Name == name {
					return n, true
				}
			}
		}
	}
	return nodeRef{}, false
}

func (p *Platform) inventoryCache(target string) *ObservationCache {
	p.inventoryMu.Lock()
	defer p.inventoryMu.Unlock()
	if p.inventories == nil {
		p.inventories = map[string]*ObservationCache{}
	}
	if p.inventories[target] == nil {
		p.inventories[target] = &ObservationCache{}
	}
	return p.inventories[target]
}

func (p *Platform) invalidateInventory() {
	for _, n := range p.Nodes() {
		p.inventoryCache(n.Target).Invalidate()
	}
}

// fetchInventory reads a node's inventory and checks that the node behind
// the SSH target is the one configured (issue #45): a swapped alias would
// otherwise place machines on the wrong node.
func (p *Platform) fetchInventory(ctx context.Context, n nodeRef) (any, error) {
	v, err := p.Backend.Call(ctx, D{"op": "inventory"}, n.Target)
	if err != nil {
		return nil, err
	}
	if err := checkInventoryNode(v, n); err != nil {
		return v, err
	}
	p.noteImages(n, v)
	return v, nil
}

func checkInventoryNode(v any, n nodeRef) error {
	if name, ok := obj(v)["node"]; ok && name != n.Name && !storedNodeOf(n.Name, str(name)) {
		slog.Error("node_name_mismatch", "configured", n.Name, "reported", name)
		return Failure{D{"ok": false, "error": D{"code": "backend_unavailable", "message": "A node answers under another name; operators must fix the site configuration", "recovery": "retry_infrastructure"}}}
	}
	return nil
}

func (e *Execution) nodeCapacity(node nodeRef, proposed D, cached bool) D {
	reservations, snapshots := e.nodeLoad(node, proposed)
	var inventory any
	at := time.Now()
	if cached {
		var err error
		inventory, at, err = e.P.inventoryCache(node.Target).Get(e.Ctx, 2*time.Second, func(ctx context.Context) (any, error) {
			return e.P.fetchInventory(ctx, node)
		})
		must(err)
	} else {
		inventory = e.Call(D{"op": "inventory"}, node.Target)
		must(checkInventoryNode(inventory, node))
		e.P.noteImages(node, inventory)
	}
	return summarize(obj(inventory), reservations, snapshots, at, node.OwnerHost)
}

// nodeLoad lists what admission counts against a node: its machines, with
// proposed in place of its stored record, and the snapshots of its machines.
func (e *Execution) nodeLoad(node nodeRef, proposed D) ([]D, []diskHold) {
	// A record on a node missing from the config counts nowhere; requests for
	// that machine still fail, but every other machine keeps its capacity view.
	on := func(m D) bool { n, ok := e.P.lookupNode(m); return ok && n.Name == node.Name }
	reservations := filter(e.S.Objects("machines"), on)
	if proposed != nil {
		reservations = filter(reservations, func(m D) bool { return integer(m["vmid"]) != integer(proposed["vmid"]) })
		if on(proposed) {
			reservations = append(reservations, proposed)
		}
	}
	holds := []diskHold{}
	// A plugin object that holds disk space counts as a snapshot does.
	for _, o := range rowsOf[pluginObject](e.S, pluginObjectRows) {
		m := e.S.Get("machines", str(o.VMID))
		// One whose machine left is held on the first node of its own site.
		if o.DiskGB > 0 && (m == nil && node == e.objectSite(o).first() || m != nil && on(m)) {
			holds = append(holds, diskHold{DiskGB: o.DiskGB, State: o.State, VMID: o.VMID, Name: o.Name})
		}
	}
	return reservations, holds
}

// nodeCapacities summarizes every node. Store reads stay on this goroutine;
// only the node adapters are asked in parallel.
// inventories reads every node's inventory at once; a node that fails has
// its failure in place of an inventory.
func (e *Execution) inventories(nodes []nodeRef, cached bool) ([]any, []time.Time, []any) {
	inventories := make([]any, len(nodes))
	times := make([]time.Time, len(nodes))
	failures := make([]any, len(nodes))
	ctx := e.Ctx
	if e.Op != nil {
		ctx = context.WithValue(ctx, operationLogKey{}, e.Op["id"])
	}
	var wg sync.WaitGroup
	for i, n := range nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			failures[i] = attempt(func() {
				fetch := func(ctx context.Context) (any, error) { return e.P.fetchInventory(ctx, n) }
				var err error
				if cached {
					inventories[i], times[i], err = e.P.inventoryCache(n.Target).Get(ctx, 2*time.Second, fetch)
				} else {
					inventories[i], err = fetch(ctx)
					times[i] = time.Now()
				}
				must(err)
			})
		}()
	}
	wg.Wait()
	return inventories, times, failures
}

func (e *Execution) nodeCapacities(s site, proposed D, cached bool) ([]D, int) {
	nodes := s.refs()
	// A site with no nodes has no capacity; it never stands for every node.
	if len(nodes) == 0 {
		return []D{}, 0
	}
	if len(nodes) == 1 {
		return []D{e.nodeCapacity(nodes[0], proposed, cached)}, 0
	}
	inventories, times, failures := e.inventories(nodes, cached)
	out := []D{}
	var failure any
	for i, n := range nodes {
		if failures[i] != nil {
			failure = failures[i]
			continue
		}
		reservations, snapshots := e.nodeLoad(n, proposed)
		out = append(out, summarize(obj(inventories[i]), reservations, snapshots, times[i], n.OwnerHost))
	}
	// Observations skip an unreachable node; fresh reads fail closed.
	if failure != nil && (!cached || len(out) == 0) {
		panic(failure)
	}
	return out, len(nodes) - len(out)
}

// combine sums node summaries for members and the public status page. Each
// machine still has to fit on one node, so every dimension also reports the
// most any single node has left.
func combine(nodes []D) D {
	// A site with no machines (no_machines) has no node to sum.
	if len(nodes) == 0 {
		return D{"checked_at": time.Now().UTC().Format(time.RFC3339Nano), "nodes": 0, "physical": D{}, "allocatable": D{}}
	}
	if len(nodes) == 1 {
		return nodes[0]
	}
	out := copyValue(nodes[0]).(map[string]any)
	sum := func(path ...string) float64 {
		total := 0.0
		for _, c := range nodes {
			v := any(c)
			for _, k := range path {
				v = obj(v)[k]
			}
			total += num(v)
		}
		return total
	}
	at := func(v any, path ...string) D {
		for _, k := range path {
			v = obj(v)[k]
		}
		return obj(v)
	}
	cpus := sum("physical", "cpu", "logical_cpus")
	utilization := 0.0
	for _, c := range nodes {
		utilization += num(at(c, "physical", "cpu")["utilization"]) * num(at(c, "physical", "cpu")["logical_cpus"])
	}
	cpu := at(out, "physical", "cpu")
	cpu["logical_cpus"], cpu["cores"] = cpus, sum("physical", "cpu", "cores")
	if cpus > 0 {
		cpu["utilization"] = utilization / cpus
	}
	for _, k := range []string{"total", "used", "free"} {
		at(out, "physical", "memory")[k] = sum("physical", "memory", k)
	}
	disk := at(out, "physical", "disk")
	for _, k := range []string{"total", "used", "free", "snapshot_gib", "snapshot_declared_gib"} {
		disk[k] = sum("physical", "disk", k)
	}
	// The fullest thin pool's metadata, like the watermark below.
	for _, c := range nodes {
		if r := at(c, "physical", "disk")["thin_metadata_readable"]; r != nil {
			if r == false || disk["thin_metadata_readable"] == nil {
				disk["thin_metadata_readable"] = r
			}
		}
		if v := at(c, "physical", "disk")["thin_metadata_used"]; v != nil && num(v) >= num(disk["thin_metadata_used"]) {
			disk["thin_metadata_used"] = v
		}
	}
	for _, dim := range []string{"vcpu", "memory_gib", "disk_gib"} {
		a := at(out, "allocatable", dim)
		largest := 0.0
		for _, c := range nodes {
			largest = max(largest, num(at(c, "allocatable", dim)["remaining"]))
		}
		for _, k := range []string{"limit", "committed", "remaining"} {
			a[k] = sum("allocatable", dim, k)
		}
		a["largest_node_remaining"] = largest
	}
	policy := at(out, "policy")
	policy["snapshot_headroom_gib"] = sum("policy", "snapshot_headroom_gib")
	// The fullest node names the watermark; snapshots count as held only
	// when every node measures them.
	blocked, level, accounting := true, "ok", "held"
	for _, c := range nodes {
		p := at(c, "policy")
		blocked = blocked && boolean(p["storage_admission_blocked"])
		if slices.Index(watermarks, str(p["storage_watermark"])) > slices.Index(watermarks, level) {
			level = str(p["storage_watermark"])
		}
		if p["snapshot_accounting"] != "held" {
			accounting = "declared"
		}
	}
	policy["storage_admission_blocked"] = blocked
	policy["storage_watermark"] = level
	policy["snapshot_accounting"] = accounting
	policy["placement"] = "each machine runs on one node; the node with the most memory left that admits it"
	out["scope"] = fmt.Sprintf("%d nodes; shared with infrastructure and other tenants", len(nodes))
	out["node_count"] = len(nodes)
	return out
}

func (e *Execution) admitOn(node nodeRef, cpu, memory, disk float64, proposed D, snapshot bool) (D, D) {
	c := e.nodeCapacity(node, proposed, false)
	return e.admits(c, cpu, memory, disk, proposed, snapshot), c
}

// admits checks a request against one node's fresh capacity summary.
func (e *Execution) admits(c D, cpu, memory, disk float64, proposed D, snapshot bool) D {
	for _, r := range []struct {
		k      string
		amount float64
	}{{"vcpu", cpu}, {"memory_gib", memory / 1024}, {"disk_gib", disk}} {
		k, amount := r.k, r.amount
		allocation := obj(obj(c["allocatable"])[k])
		if amount+num(allocation["committed"]) > num(allocation["limit"]) {
			detail := D{"dimension": k, "requested": amount, "remaining": allocation["remaining"]}
			if k == "memory_gib" {
				// Say why a small host admits little (#1200).
				reserve := num(obj(c["policy"])["memory_reserve_gib"])
				detail["memory_reserve_gib"] = reserve
				failSaying("capacity_exhausted", "", "Node admission limit: {reserve} GiB of the node's RAM is kept as a reserve", D{"reserve": fmt.Sprintf("%.2f", reserve)}, detail)
			}
			fail("capacity_exhausted", "Node admission limit", detail)
		}
	}
	policy := obj(c["policy"])
	if snapshot && disk > num(policy["snapshot_headroom_gib"]) {
		fail("capacity_exhausted", "A snapshot of this disk could outgrow the node's physical headroom")
	}
	growing := disk > 0
	if proposed != nil {
		old := e.S.Get("machines", str(proposed["vmid"]))
		growing = growing || diskGB(proposed) > diskGB(old)
		// A machine that moves writes its whole disk into the new node's pool.
		growing = growing || (len(old) > 0 && proposed["node"] != nil && str(proposed["node"]) != str(old["node"]))
	}
	if growing && boolean(policy["storage_admission_blocked"]) {
		fail("capacity_exhausted", "Storage usage exceeds admission ceiling")
	}
	return D{"accepted": true, "checked_at": c["checked_at"], "reserved": false}
}

// Place picks the node for new machines on site s: among its nodes that
// admit the whole request, the one with the most memory left after it.
// Nothing is reserved; apply places again inside its own admission check.
// A machine never leaves its site (PLAN 8.4).
func (e *Execution) Place(s site, cpu, memory, disk float64, skip ...string) (nodeRef, D) {
	return e.PlaceNew(s, cpu, memory, disk, nil, skip...)
}

// PlaceNew is Place for machines made from an image, which the node must have.
func (e *Execution) PlaceNew(s site, cpu, memory, disk float64, machines []D, skip ...string) (nodeRef, D) {
	nodes := []nodeRef{}
	for _, n := range s.refs() {
		if !e.drained(n.Name) && !contains(skip, n.Name) {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 {
		failSaying("capacity_exhausted", "", "No node of site {site} accepts new machines", D{"site": s.Name}, D{"recovery": "retry_infrastructure", "site": s.Name})
	}
	if len(nodes) == 1 && len(s.Nodes) == 1 {
		admission, _ := e.admitOn(nodes[0], cpu, memory, disk, nil, false)
		if refusal := e.P.imageRefusal(s, nodes[0], machines); refusal != nil {
			panic(refusal)
		}
		return nodes[0], admission
	}
	// Fresh reads of every node at once; a node that cannot be read or does
	// not admit the request is skipped.
	inventories, times, failures := e.inventories(nodes, false)
	var best nodeRef
	var admission D
	// lacking is said only when no node refused for another reason: a node
	// that is full or away may have the image, and the request can wait for it.
	var refusal, lacking any
	most := -1.0
	for i, n := range nodes {
		var accepted, c D
		if failures[i] != nil {
			if _, ok := failures[i].(Failure); !ok {
				panic(failures[i])
			}
			refusal = moreTelling(refusal, failures[i])
			continue
		}
		if obj(inventories[i])["tenant_route"] == false {
			// Its guests could not reach the gateway, the control plane or the
			// internet: the VRF lost its default route (an FRR fault, 2026-10-20).
			slog.Warn("node_without_tenant_route", "node", n.Name)
			// A capacity refusal from another node says more.
			refusal = moreTelling(refusal, Failure{D{"ok": false, "error": D{"code": "backend_unavailable", "message": "No node can route tenant traffic", "recovery": "retry_infrastructure"}}})
			continue
		}
		if f := attempt(func() {
			reservations, snapshots := e.nodeLoad(n, nil)
			c = summarize(obj(inventories[i]), reservations, snapshots, times[i], n.OwnerHost)
			accepted = e.admits(c, cpu, memory, disk, nil, false)
		}); f != nil {
			if _, ok := f.(Failure); !ok {
				panic(f)
			}
			refusal = moreTelling(refusal, f)
			continue
		}
		if f := e.P.imageRefusal(s, n, machines); f != nil {
			lacking = f
			continue
		}
		if left := num(obj(obj(c["allocatable"])["memory_gib"])["remaining"]) - memory/1024; left > most {
			best, admission, most = n, accepted, left
		}
	}
	if most < 0 && refusal == nil {
		panic(lacking)
	}
	if most < 0 {
		panic(refusal)
	}
	return best, admission
}

// moreTelling keeps the refusal that says most when every node refuses
// (issue #45): a capacity answer from one node over another's outage.
func moreTelling(kept, next any) any {
	code := func(f any) any {
		if x, ok := f.(Failure); ok {
			return obj(x.Result["error"])["code"]
		}
		return nil
	}
	if kept == nil || (code(kept) == "backend_unavailable" && code(next) != "backend_unavailable") {
		return next
	}
	return kept
}

// drained reports whether an admin took the node out of placement.
func (e *Execution) drained(name string) bool {
	return boolean(e.S.SiteGet("node", name)["drained"])
}

// drainedSince is when the node left placement, 0 for one that is in it or
// that was drained before carrel kept the time and no check has seen yet.
func (e *Execution) drainedSince(name string) float64 {
	if r := e.S.SiteGet("node", name); boolean(r["drained"]) {
		return num(r["drained_at"])
	}
	return 0
}

// roomElsewhere names the open node of the machine's site that has the most
// memory left after taking it at its new size, or "" when none has room. It
// reads the nodes' cached inventories: it is a hint, and the move checks again.
func (e *Execution) roomElsewhere(m, spec D) string {
	s, best, most := e.P.siteOf(m), "", -1.0
	from := e.P.nodeOf(m).Name
	nodes := []nodeRef{}
	for _, n := range s.refs() {
		if n.Name != from && !e.drained(n.Name) {
			nodes = append(nodes, n)
		}
	}
	inventories, times, failures := e.inventories(nodes, true)
	for i, n := range nodes {
		if failures[i] != nil || obj(inventories[i])["tenant_route"] == false {
			continue
		}
		proposed := merge(m, spec, D{"node": n.Name})
		_ = attempt(func() {
			reservations, snapshots := e.nodeLoad(n, proposed)
			c := summarize(obj(inventories[i]), reservations, snapshots, times[i], n.OwnerHost)
			e.admits(c, 0, 0, 0, proposed, false)
			if left := num(obj(obj(c["allocatable"])["memory_gib"])["remaining"]); left > most {
				best, most = n.Name, left
			}
		})
	}
	return best
}

// admitResize checks a larger machine against its own node. When that node is
// full and another has room, the refusal says so: the member cannot see the
// nodes, and an admin can move the machine (#1775).
func (e *Execution) admitResize(m, spec D, w D) {
	refusal := attempt(func() { e.Admission(e.P.siteOf(m), e.P.nodeOf(m), 0, 0, 0, merge(m, spec), false) })
	if refusal == nil {
		return
	}
	f, ok := refusal.(Failure)
	if !ok || obj(f.Result["error"])["code"] != "capacity_exhausted" || !movable(m) {
		panic(refusal)
	}
	to := e.roomElsewhere(m, spec)
	if to == "" {
		panic(refusal)
	}
	t := e.S.TenantN(integer(m["tenant_n"]))
	problem := merge(obj(f.Result["error"]))
	hint := D{"tool": "machine_migrate", "tenant": t["slug"], "machine": m["name"], "node": to}
	message := str(problem["message"]) + ". Node " + to + " has room for the new size: "
	if held := e.pluginHeld(integer(t["n"]), m["vmid"], "migrate"); len(held) > 0 {
		plural, _, _, _ := heldWords(held)
		message += "the machine can move there once its " + plural + " are deleted"
		hint["blocked_by"] = plural
	} else if boolean(w["admin"]) {
		message += "move the machine there with machine_migrate, then resize it again"
	} else {
		message += "ask an admin to move the machine there, then resize it again"
	}
	problem["message"] = message
	problem["details"] = merge(obj(problem["details"]), D{"move": hint})
	panic(Failure{merge(f.Result, D{"error": problem})})
}

// record stores the node on a machine.
func (n nodeRef) record(spec D) D { return merge(spec, D{"node": n.Name}) }

// storedNodeOf reports whether carrel name is a stored site's name for the
// Proxmox node reported: s<id>-<node> (pairedNodeName). A stored site's
// node answers under its own name, which carrel prefixes to keep every
// site's node names apart (#1088, #1098).
func storedNodeOf(name, reported string) bool {
	rest, ok := strings.CutPrefix(name, "s")
	if !ok {
		return false
	}
	id, node, ok := strings.Cut(rest, "-")
	if !ok || id == "" || strings.Trim(id, "0123456789") != "" {
		return false
	}
	return reported != "" && node == reported
}
