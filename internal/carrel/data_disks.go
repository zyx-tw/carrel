package carrel

import "fmt"

// Data disks (#1937): extra virtual disks on a VM, beside the boot disk, each
// with an optional serial number. An install test reads the serials to pick
// its target disk, so a test site can run as a Carrel machine. They count in
// the disk quota and go with the machine.
const (
	maxDataDisks     = 4
	minDataDiskSize  = 1
	maxDataDiskSize  = 1000
	dataDiskSerialRE = `^[A-Za-z0-9_-]{1,20}$`
)

// dataDiskSlot is the Proxmox key of the i-th data disk: scsi1 onwards, after
// the boot disk scsi0.
func dataDiskSlot(i int) string { return fmt.Sprintf("scsi%d", i+1) }

// dataDisksGB is the size of every data disk of a machine, in GiB.
func dataDisksGB(m D) float64 {
	sum := 0.0
	for _, d := range dicts(m["data_disks"]) {
		sum += num(d["size_gb"])
	}
	return sum
}

// parseDataDisks checks the data_disks argument against the disks a machine
// has already (none at creation). The list is the whole wanted list: the
// disks already there come first in the same order with the same serial, and
// may only grow; new disks follow. A disk is never removed: the machine takes
// them with it when deleted.
func parseDataDisks(m D, value any, have []D) []D {
	if m["kind"] != "vm" {
		fail("invalid", "Only a VM takes data disks", D{"recovery": "revise_request"})
	}
	if m["database"] != nil || m["data_disk_gb"] != nil {
		fail("invalid", "A database keeps its own data disk; leave data_disks unset", D{"recovery": "revise_request"})
	}
	list, ok := value.([]any)
	if !ok {
		fail("invalid", "data_disks must be a list of {size_gb, serial}", D{"recovery": "revise_request"})
	}
	if len(list) > maxDataDisks {
		failSaying("invalid", "", "A machine has at most {max} data disks", D{"max": maxDataDisks}, D{"recovery": "revise_request"})
	}
	if len(list) < len(have) {
		fail("invalid", "Data disks cannot be removed; list the disks the machine has first, then new ones", D{"recovery": "revise_request", "data_disks": have})
	}
	seen := map[string]bool{}
	out := make([]D, 0, len(list))
	for i, raw := range list {
		d := obj(raw)
		for k := range d {
			if k != "size_gb" && k != "serial" {
				fail("invalid", "A data disk has only size_gb and serial", D{"recovery": "revise_request"})
			}
		}
		size := integer(d["size_gb"])
		if num(d["size_gb"]) != float64(size) || size < minDataDiskSize || size > maxDataDiskSize {
			failSaying("invalid", "", "data_disks[{index}].size_gb must be a whole number from {min} to {max}", D{"index": i, "min": minDataDiskSize, "max": maxDataDiskSize}, D{"recovery": "revise_request"})
		}
		disk := D{"slot": dataDiskSlot(i), "size_gb": size}
		if d["serial"] != nil {
			serial, ok := d["serial"].(string)
			// The serial goes into a Proxmox drive option: no comma or equals
			// sign may reach it.
			if !ok || !matches(dataDiskSerialRE, serial) {
				failSaying("invalid", "", "data_disks[{index}].serial must match {pattern}", D{"index": i, "pattern": dataDiskSerialRE}, D{"recovery": "revise_request"})
			}
			if seen[serial] {
				fail("invalid", "Each data disk serial must be different", D{"recovery": "revise_request", "serial": serial})
			}
			seen[serial] = true
			disk["serial"] = serial
		}
		if i < len(have) {
			old := have[i]
			if str(old["serial"]) != str(disk["serial"]) {
				failSaying("invalid", "", "data_disks[{index}] is a disk the machine has; keep its serial", D{"index": i}, D{"recovery": "revise_request", "data_disks": have})
			}
			if size < integer(old["size_gb"]) {
				fail("invalid", "Virtual disks cannot shrink", D{"recovery": "revise_request", "data_disks": have})
			}
		}
		out = append(out, disk)
	}
	return out
}

// requireDataDisks checks the node's answer to a create or a resize: it
// counts the data disks it attached. Node programs older than the control
// plane leave the count out, and the machine would be charged for disks it
// does not have.
func requireDataDisks(m, result D) {
	want := len(dicts(m["data_disks"]))
	if want == 0 {
		return
	}
	if result["data_disks"] == nil || integer(result["data_disks"]) != want {
		fail("internal", "The node did not attach the data disks; its node programs may be older than the control plane", D{"recovery": "contact_administrator", "data_disks": want, "attached": result["data_disks"]})
	}
}
