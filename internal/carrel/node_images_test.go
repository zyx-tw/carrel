package carrel

import (
	"context"
	"errors"
	"testing"
)

const testImageKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGoldenGoldenGoldenGoldenGoldenGoldenGoldAAA golden"

// imageNodes makes each node of nodeFixture report the given images; nil
// reports none, as a node with older programs does.
func imageNodes(t *testing.T, reports map[string]any) (*Platform, *fakeBackend) {
	t.Helper()
	p, b, _ := nodeFixture(t)
	call := b.call
	b.call = func(r D, target string) (any, error) {
		v, err := call(r, target)
		if r["op"] == "inventory" && err == nil {
			report, ok := reports[target]
			if !ok {
				return nil, errors.New("node is down")
			}
			delete(obj(v), "images")
			if report != nil {
				obj(v)["images"] = report
			}
		}
		return v, err
	}
	return p, b
}

func environments(images []D) map[string]string {
	out := map[string]string{}
	for _, i := range images {
		out[str(i["kind"])+":"+str(i["name"])] = str(i["environment"])
	}
	return out
}

func wantImages(t *testing.T, got []D, want map[string]string) {
	t.Helper()
	have := environments(got)
	if len(have) != len(want) {
		t.Fatalf("images %v, want %v", have, want)
	}
	for k, v := range want {
		if have[k] != v {
			t.Fatalf("%s is %q, want %q in %v", k, have[k], v, have)
		}
	}
}

// TestCatalogImagesAreTheNodes: the catalog says what a machine gets (#1823):
// vendor for a template that was not prepared, and no image nobody has.
func TestCatalogImagesAreTheNodes(t *testing.T) {
	report := func(vm D, ct ...any) D { return D{"vm": vm, "ct": append([]any{}, ct...)} }
	full := report(D{"debian-13-minimal": "minimal", "debian-13": "development"}, "debian-13")
	for name, tc := range map[string]struct {
		reports map[string]any
		want    map[string]string
	}{
		"vendor templates, one container image": {
			map[string]any{"node-01": report(D{"debian-13-minimal": "minimal", "debian-13": "vendor", "ubuntu-24.04": "vendor"}, "debian-13"), "node-02": report(D{}), "node-03": report(D{})},
			map[string]string{"vm:debian-13-minimal": "minimal", "vm:debian-13": "vendor", "vm:ubuntu-24.04": "vendor", "ct:debian-13": "minimal"},
		},
		"prepared on one node, vendor on another": {
			map[string]any{"node-01": full, "node-02": report(D{"debian-13-minimal": "minimal", "debian-13": "vendor"}), "node-03": full},
			map[string]string{"vm:debian-13-minimal": "minimal", "vm:debian-13": "vendor", "ct:debian-13": "minimal"},
		},
		"a word carrel does not know": {
			map[string]any{"node-01": report(D{"debian-13": "everything"}), "node-02": report(D{}), "node-03": report(D{})},
			map[string]string{"vm:debian-13": "unknown"},
		},
		"older programs and a node that is down": {
			map[string]any{"node-01": nil, "node-02": full},
			map[string]string{"vm:debian-13-minimal": "minimal", "vm:debian-13": "development", "vm:ubuntu-24.04": "unknown", "ct:debian-13": "minimal", "ct:ubuntu-24.04": "minimal"},
		},
		"container templates not read": {
			map[string]any{"node-01": D{"vm": D{"debian-13": "development"}}, "node-02": report(D{}), "node-03": report(D{})},
			map[string]string{"vm:debian-13": "development", "ct:debian-13": "minimal", "ct:ubuntu-24.04": "minimal"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := imageNodes(t, tc.reports)
			wantImages(t, p.execution(context.Background()).catalogImages(), tc.want)
		})
	}
}

// TestCatalogKeepsTheLastAnswer: a node that goes down keeps what it said,
// and a fresh answer is not asked for again.
func TestCatalogKeepsTheLastAnswer(t *testing.T) {
	reports := map[string]any{}
	for _, n := range []string{"node-01", "node-02", "node-03"} {
		reports[n] = D{"vm": D{"debian-13": "vendor"}, "ct": []any{}}
	}
	p, b := imageNodes(t, reports)
	e, want := p.execution(context.Background()), map[string]string{"vm:debian-13": "vendor"}
	wantImages(t, e.catalogImages(), want)
	asked := b.count("inventory")
	wantImages(t, e.catalogImages(), want)
	if b.count("inventory") != asked {
		t.Fatal("a fresh answer was asked for again")
	}
	clear(reports)
	p.invalidateInventory()
	for target, r := range p.images {
		r.at = r.at.Add(-2 * nodeImagesTTL)
		p.images[target] = r
	}
	wantImages(t, e.catalogImages(), want)
	if b.count("inventory") == asked {
		t.Fatal("an old answer was not asked for again")
	}
}

// TestPlacementNeedsTheImage: a machine goes to a node that has its image,
// and is refused before anything is reserved when none has.
func TestPlacementNeedsTheImage(t *testing.T) {
	minimal := D{"vm": D{"debian-13-minimal": "minimal"}, "ct": []any{}}
	p, _ := imageNodes(t, map[string]any{"node-01": D{"vm": D{"debian-13-minimal": "minimal", "debian-13": "vendor"}, "ct": []any{}}, "node-02": minimal, "node-03": minimal})
	alice := person("alice", false)
	create := func(a D) D {
		return p.Execute(context.Background(), "machine_create", merge(D{"name": "m1", "ssh_keys": []any{testImageKey}, "dry_run": true}, a), alice)
	}
	if r := create(D{"image": "debian-13"}); r["ok"] != true {
		t.Fatal(r)
	}
	// carrel01 has the least memory left, and only it has the image.
	e := p.execution(context.Background())
	if n, _ := e.PlaceNew(p.home(), 1, 1024, 10, []D{{"kind": "vm", "image": "debian-13"}}); n.Name != "carrel01" {
		t.Fatal("placed on", n.Name)
	}
	if n, _ := e.PlaceNew(p.home(), 1, 1024, 10, []D{{"kind": "vm", "image": "tenant:image:own"}}); n.Name != "carrel02" {
		t.Fatal("an imported image needs no template", n.Name)
	}
	for _, a := range []D{{"image": "ubuntu-24.04"}, {"kind": "ct", "image": "debian-13"}} {
		if r := create(a); obj(r["error"])["code"] != "unsupported" {
			t.Fatal(a, r)
		}
	}
	// A site of one node refuses too.
	p.Config.Nodes = p.Config.Nodes[1:2]
	if r := create(D{"image": "debian-13"}); obj(r["error"])["code"] != "unsupported" {
		t.Fatal(r)
	}
	// The same check stands before a deployment.
	r := p.Execute(context.Background(), "deployment_plan", D{"machines": []any{D{"name": "m1", "image": "ubuntu-24.04", "ssh_keys": []any{testImageKey}}}}, alice)
	if obj(r["error"])["code"] != "unsupported" {
		t.Fatal(r)
	}
}
